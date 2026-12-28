package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/credential"
)

const (
	// The state of the action, which GitHub gives its last step as STATE_<name>.
	grantsState = "telltale_grants"
	filesState  = "telltale_files"
	issuedFile  = "issued.json"

	// minMasked is the shortest value that is masked wherever a log has it: a
	// shorter one is no secret, and would hide too much.
	minMasked = 8
)

// githubJob is the job that a command runs in, by what GitHub sets for it.
type githubJob struct {
	broker string
	// http must not follow redirects.
	http *http.Client
	// out is what GitHub reads commands such as add-mask from.
	out io.Writer
}

func newGitHubActionsCommand(gateway http.RoundTripper) *cobra.Command {
	var address string
	var release bool
	var want asked
	var variables *[]string
	cmd := &cobra.Command{
		Use: "github-actions <role>...", Short: "Give the later steps of a GitHub Actions job the credentials of roles",
		Long: "Give the later steps of a GitHub Actions job the credentials of roles, as masked environment variables. The job signs in with the token that GitHub signs for it, which needs the permission `id-token: write`.\n\n" +
			"The action flanksource/telltale/actions/access runs this, and gives the roles back as the job ends.",
		Example: "  telltale access github-actions dns-read --broker https://access.example.com",
		RunE: func(cmd *cobra.Command, args []string) error {
			client := credential.Client(gateway)
			client.Timeout = 30 * time.Second
			job := githubJob{broker: address, http: client, out: cmd.OutOrStdout()}
			if err := api.CheckAddress(address); err != nil {
				return err
			}
			if release {
				if len(args) > 0 {
					return errors.New("--release gives back all that the job was given: name no roles")
				}
				return job.release(cmd.Context(), splitList(os.Getenv("STATE_"+grantsState)), os.Getenv("STATE_"+filesState))
			}
			if len(args) == 0 {
				return errors.New("name one or more roles")
			}
			if want.duration < time.Minute || want.duration%time.Minute != 0 {
				return fmt.Errorf("--duration must be in whole minutes, such as 15m, not %s", want.duration)
			}
			named, err := variablesOf(*variables, args)
			if err != nil {
				return err
			}
			return job.give(cmd, args, want, credential.Options{Variables: named, Transport: gateway})
		},
	}
	cmd.Flags().StringVar(&address, "broker", "", "Address of the access broker")
	cmd.Flags().DurationVar(&want.duration, "duration", 15*time.Minute, "How long the job needs the roles, up to each one's maxDuration")
	cmd.Flags().StringVar(&want.reason, "reason", "", "Why, for the broker's log (default: the repository and the run)")
	cmd.Flags().BoolVar(&release, "release", false, "Give back what this job was given")
	variables = variableFlag(cmd)
	if err := cmd.MarkFlagRequired("broker"); err != nil {
		panic(err)
	}
	return cmd
}

func splitList(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return r == ',' })
}

// give asks for the roles, and leaves nothing behind where one cannot be had.
func (j githubJob) give(cmd *cobra.Command, roles []string, want asked, options credential.Options) (err error) {
	ctx := cmd.Context()
	for _, name := range []string{"GITHUB_ENV", "GITHUB_STATE", "RUNNER_TEMP"} {
		if os.Getenv(name) == "" {
			return fmt.Errorf("%s is not set: this is for a step of a GitHub Actions job", name)
		}
	}
	if want.reason == "" {
		want.reason = fmt.Sprintf("GitHub Actions: %s, run %s", os.Getenv("GITHUB_REPOSITORY"), os.Getenv("GITHUB_RUN_ID"))
	}
	client, err := j.client(ctx)
	if err != nil {
		return err
	}
	offered, err := client.Roles(ctx)
	if err != nil {
		return err
	}
	wanted, err := want.of(offered, roles)
	if err != nil {
		return err
	}
	directory, err := os.MkdirTemp(os.Getenv("RUNNER_TEMP"), "telltale-access-")
	if err != nil {
		return err
	}
	var grants []string
	defer func() {
		if err != nil {
			err = errors.Join(err, j.release(context.WithoutCancel(ctx), grants, directory))
		}
	}()
	held, failed := accessSignIn{poll: time.Second}.ask(cmd, client, wanted, want)
	for _, grant := range held {
		grants = append(grants, grant.ID)
	}
	if failed != nil {
		return failed
	}
	if err := j.remember(grants, directory); err != nil {
		return err
	}
	var issued []credential.Issued
	// They are kept so that those which an upstream can end are ended with the job.
	defer func() {
		if err != nil {
			err = errors.Join(err, discard(issued))
		}
	}()
	for _, grant := range held {
		one, err := client.Credential(ctx, grant.ID)
		if err != nil {
			return fmt.Errorf("role %s: %w", grant.Role, err)
		}
		// Before anything else can print it.
		if err := j.mask(secretsOf(one)...); err != nil {
			return err
		}
		issued = append(issued, one)
	}
	made, err := install(issued, options)
	if err != nil {
		return err
	}
	if err := made.unopposed(); err != nil {
		return err
	}
	kept, err := json.Marshal(issued)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(directory, issuedFile), kept, 0o600); err != nil {
		return err
	}
	// Last, so that no step gets what was given back.
	if err := j.export(made, directory); err != nil {
		return err
	}
	for _, one := range issued {
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "The credential of %s ends at %s\n", one.Role, one.Expires.UTC().Format("15:04 MST")); err != nil {
			return err
		}
	}
	return nil
}

// client asks the broker as the job.
func (j githubJob) client(ctx context.Context) (*api.Client, error) {
	token, err := j.token(ctx)
	if err != nil {
		return nil, err
	}
	return &api.Client{Address: j.broker, HTTP: j.http, Token: func(context.Context) (string, error) { return token, nil }}, nil
}

// token is what GitHub signs for the job, to show to the broker alone.
func (j githubJob) token(ctx context.Context) (string, error) {
	address, bearer := os.Getenv("ACTIONS_ID_TOKEN_REQUEST_URL"), os.Getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")
	if address == "" || bearer == "" {
		return "", errors.New("GitHub gives this job no token: add `id-token: write` to its permissions")
	}
	asked, err := url.Parse(address)
	if err != nil {
		return "", errors.New("ACTIONS_ID_TOKEN_REQUEST_URL is not an address")
	}
	query := asked.Query()
	query.Set("audience", j.broker)
	asked.RawQuery = query.Encode()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, asked.String(), nil)
	if err != nil {
		return "", err
	}
	r.Header.Set("Authorization", "Bearer "+bearer)
	answer, err := j.http.Do(r)
	if err != nil {
		return "", fmt.Errorf("ask GitHub for the job's token: %w", err)
	}
	defer func() { _ = answer.Body.Close() }()
	var told struct {
		Value string `json:"value"`
	}
	if err := json.UnmarshalRead(io.LimitReader(answer.Body, 1<<20), &told); err != nil || answer.StatusCode != http.StatusOK || told.Value == "" {
		return "", fmt.Errorf("ask GitHub for the job's token: it answered %s", answer.Status)
	}
	return told.Value, j.mask(told.Value)
}

// secretsOf are the texts in a credential that a log could show, also from a file.
func secretsOf(issued credential.Issued) []string {
	var data any
	if json.Unmarshal(issued.Data, &data) != nil {
		return []string{string(issued.Data)}
	}
	var found []string
	var walk func(any)
	walk = func(value any) {
		switch value := value.(type) {
		case string:
			found = append(found, value)
		case []any:
			for _, one := range value {
				walk(one)
			}
		case map[string]any:
			for _, one := range value {
				walk(one)
			}
		}
	}
	walk(data)
	return found
}

// mask has GitHub hide values in the job's log. It works by line.
func (j githubJob) mask(values ...string) error {
	escape := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	for _, value := range values {
		for line := range strings.Lines(value) {
			if line = strings.TrimSpace(line); len(line) < minMasked {
				continue
			}
			if _, err := fmt.Fprintf(j.out, "::add-mask::%s\n", escape.Replace(line)); err != nil {
				return err
			}
		}
	}
	return nil
}

// unopposed refuses variables that a tool may prefer: GitHub has no way to take
// one from the later steps.
func (e *environment) unopposed() error {
	var errs []error
	for _, name := range e.unset {
		if _, replaced := e.set[name]; !replaced && os.Getenv(name) != "" {
			errs = append(errs, fmt.Errorf("the job sets %s, which the tools may use in place of this credential: remove it from the job", name))
		}
	}
	return errors.Join(errs...)
}

// export gives the later steps the variables and files.
func (j githubJob) export(made *environment, directory string) error {
	if err := j.mask(slices.Collect(maps.Values(made.set))...); err != nil {
		return err
	}
	for i, file := range made.files {
		// Two services may name theirs alike.
		at := filepath.Join(directory, fmt.Sprint(i), filepath.Base(file.Name))
		if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(at, file.Content, 0o600); err != nil {
			return err
		}
		made.set[file.Variable] = at
	}
	return appendVariables("GITHUB_ENV", made.set)
}

func (j githubJob) remember(grants []string, directory string) error {
	return appendVariables("GITHUB_STATE", map[string]string{grantsState: strings.Join(grants, ","), filesState: directory})
}

// appendVariables writes to one of the files that GitHub reads after a step. The
// delimiter is random, so that no value can end itself and set another.
func appendVariables(file string, values map[string]string) (err error) {
	var text bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(values)) {
		end := "telltale-" + rand.Text()
		fmt.Fprintf(&text, "%s<<%s\n%s\n%s\n", name, end, values[name], end)
	}
	out, err := os.OpenFile(os.Getenv(file), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	defer func() { err = errors.Join(err, out.Close()) }()
	_, err = out.Write(text.Bytes())
	return err
}

// release gives everything back, also where a part of it fails.
func (j githubJob) release(ctx context.Context, grants []string, directory string) error {
	var errs []error
	if directory != "" {
		var issued []credential.Issued
		text, err := os.ReadFile(filepath.Join(directory, issuedFile))
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			errs = append(errs, err)
		case json.Unmarshal(text, &issued) != nil:
			errs = append(errs, errors.New("the credentials that the job was given cannot be read, so they end by themselves"))
		}
		errs = append(errs, discard(issued), os.RemoveAll(directory))
	}
	if len(grants) == 0 {
		return errors.Join(errs...)
	}
	client, err := j.client(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	open, err := client.Grants(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, id := range grants {
		if slices.ContainsFunc(open, func(grant api.Grant) bool { return grant.ID == id }) {
			errs = append(errs, client.Revoke(ctx, id))
		}
	}
	return errors.Join(errs...)
}
