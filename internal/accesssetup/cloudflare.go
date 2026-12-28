package accesssetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Cloudflare makes API tokens, and puts them straight into Secrets Store. It works
// through Cloudflare's own tools, which sign in: cf may be allowed to make tokens,
// and only Wrangler takes a secret from its input and not from its command line.
type Cloudflare struct {
	CF, Wrangler []string
	API          string
	Transport    http.RoundTripper
	In           io.Reader
	Out          io.Writer
	Poll         time.Duration
}

// Token is what to make, and where it goes.
type Token struct {
	Account string
	// Zone is the only one that the token is for. Without it, it is for the account.
	Zone        string
	Name        string
	Permissions []string
	// Scopes are what the login needs to hand out the permissions, such as dns.write.
	Scopes        []string
	Store, Secret string
	Expires       time.Time
}

func (t Token) resource() string {
	if t.Zone != "" {
		return "com.cloudflare.api.account.zone." + t.Zone
	}
	return "com.cloudflare.api.account." + t.Account
}

// Plan is what Create does.
func (t Token) Plan() []string {
	where := "the account " + t.Account
	if t.Zone != "" {
		where = "the zone " + t.Zone + " alone"
	}
	return []string{
		"Sign in to Cloudflare in your browser, with a login that may make tokens and is gone afterwards",
		fmt.Sprintf("Make the token %q with %s for %s, until %s", t.Name, strings.Join(t.Permissions, ", "), where, t.Expires.Format(time.DateOnly)),
		fmt.Sprintf("Try the token, and put it into the Secrets Store %s as %s", t.Store, t.Secret),
	}
}

// Create leaves no token behind that it could not store.
func (c Cloudflare) Create(ctx context.Context, token Token) (err error) {
	profile := fmt.Sprintf("telltale-setup-%d", time.Now().UnixNano())
	login := append([]string{"auth", "create", profile, "--scopes", "account_api_tokens:create", "secrets_store:write"}, token.Scopes...)
	// What is left behind is removed also when this is stopped.
	after := context.WithoutCancel(ctx)
	defer func() {
		if _, problem := c.cf(after, token.Account, "auth", "delete", profile); problem != nil {
			err = errors.Join(err, fmt.Errorf("the login is still there; remove it with `cf auth delete %s`: %w", profile, problem))
		}
	}()
	command := c.command(ctx, c.CF, token.Account, login...)
	command.Stdin, command.Stdout, command.Stderr = c.In, c.Out, c.Out
	if err := command.Run(); err != nil {
		return fmt.Errorf("sign in to Cloudflare: %w", err)
	}

	var groups []struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Selectable *bool  `json:"is_selectable"`
	}
	if err := c.ask(ctx, token.Account, &groups, "accounts", "tokens", "permission-groups", "list", "--profile", profile); err != nil {
		return err
	}
	var allowed []map[string]string
	for _, name := range token.Permissions {
		var found []string
		for _, group := range groups {
			if group.Name == name && (group.Selectable == nil || *group.Selectable) {
				found = append(found, group.ID)
			}
		}
		if len(found) != 1 {
			return fmt.Errorf("this login can hand out %d permissions named %q, not 1", len(found), name)
		}
		allowed = append(allowed, map[string]string{"id": found[0]})
	}
	var stored []struct{ ID, Name string }
	if err := c.ask(ctx, token.Account, &stored, "secrets-store", "secrets", "list", "--store-id", token.Store, "--profile", profile); err != nil {
		return err
	}

	body, err := json.Marshal(map[string]any{
		"name": token.Name, "expires_on": token.Expires.UTC().Format(time.RFC3339),
		"policies": []any{map[string]any{"effect": "allow", "permission_groups": allowed, "resources": map[string]string{token.resource(): "*"}}},
	})
	if err != nil {
		return err
	}
	var made struct {
		ID    string `json:"id"`
		Value string `json:"value"`
	}
	if err := c.ask(ctx, token.Account, &made, "accounts", "tokens", "create", "--body", string(body), "--profile", profile); err != nil {
		return err
	}
	if made.ID == "" || made.Value == "" {
		return fmt.Errorf("Cloudflare gave no token; look for %q among the account's API tokens", token.Name)
	}
	err = c.try(ctx, token.Account, made.Value)
	if err == nil {
		target := []string{"create", token.Store, "--name", token.Secret}
		if i := slices.IndexFunc(stored, func(s struct{ ID, Name string }) bool { return s.Name == token.Secret }); i >= 0 {
			target = []string{"update", token.Store, "--secret-id", stored[i].ID}
		}
		_, err = c.run(ctx, c.Wrangler, token.Account, made.Value, append(append([]string{"secrets-store", "secret"}, target...), "--scopes", "workers", "--remote")...)
	}
	if err == nil {
		return nil
	}
	if _, problem := c.cf(after, token.Account, "accounts", "tokens", "delete", made.ID, "--force", "--profile", profile); problem != nil {
		return errors.Join(err, fmt.Errorf("the token %q was not stored and is still there; delete it in Cloudflare: %w", token.Name, problem))
	}
	return fmt.Errorf("the new token was not stored, and is deleted again: %w", err)
}

// try waits until the token works: a new one takes some seconds.
func (c Cloudflare) try(ctx context.Context, account, value string) error {
	ctx, stop := context.WithTimeout(ctx, 10*c.Poll+20*time.Second)
	defer stop()
	client := http.Client{Transport: c.Transport}
	for attempt := 1; ; attempt++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.API+"/accounts/"+account+"/tokens/verify", nil)
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Bearer "+value)
		response, err := client.Do(request)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return nil
			}
			err = fmt.Errorf("Cloudflare answered %s", response.Status)
		}
		if attempt == 9 {
			return fmt.Errorf("the new token does not work: %w", err)
		}
		if err := wait(ctx, c.Poll); err != nil {
			return err
		}
	}
}

// ask reads what cf answers, with or without the envelope of the API.
func (c Cloudflare) ask(ctx context.Context, account string, into any, args ...string) error {
	out, err := c.cf(ctx, account, args...)
	if err != nil {
		return err
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(out, &envelope) == nil && len(envelope.Result) > 0 {
		out = envelope.Result
	}
	// The answer can have the token, so it is not in the error.
	if json.Unmarshal(out, into) != nil {
		return fmt.Errorf("cf %s: the answer is not as expected", strings.Join(args[:3], " "))
	}
	return nil
}

func (c Cloudflare) cf(ctx context.Context, account string, args ...string) ([]byte, error) {
	return c.run(ctx, c.CF, account, "", args...)
}

func (c Cloudflare) run(ctx context.Context, tool []string, account, input string, args ...string) ([]byte, error) {
	command := c.command(ctx, tool, account, args...)
	var out, problems bytes.Buffer
	command.Stdin, command.Stdout, command.Stderr = strings.NewReader(input), &out, &problems
	if err := command.Run(); err != nil {
		said := strings.TrimSpace(problems.String())
		if input != "" {
			said = strings.ReplaceAll(said, input, "…")
		}
		return nil, fmt.Errorf("%s: %w: %s", strings.Join(args[:min(3, len(args))], " "), err, said)
	}
	return out.Bytes(), nil
}

// command is without the tokens of the environment, which would go before the login.
func (c Cloudflare) command(ctx context.Context, tool []string, account string, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, tool[0], append(slices.Clone(tool[1:]), args...)...)
	command.Env = append(slices.DeleteFunc(os.Environ(), func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		return slices.Contains([]string{"CLOUDFLARE_API_TOKEN", "CF_API_TOKEN", "CLOUDFLARE_API_KEY", "CF_API_KEY", "CLOUDFLARE_API_BASE_URL"}, name)
	}), "CLOUDFLARE_ACCOUNT_ID="+account)
	return command
}
