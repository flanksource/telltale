package cli

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/internal/terminalui"
	"github.com/flanksource/telltale/pkg/access/github"
)

const (
	newRing = "telltale-access"
	// permissionsShown is how many lines the list of permissions has at once.
	permissionsShown = 16
)

var projectLine = regexp.MustCompile(`(?m)^\s*project\s*=\s*(\S+)\s*$`)

func askApp(q *questions, cmd *cobra.Command, args []string) ([]string, error) {
	if !lacksRequired(cmd) {
		return args, nil
	}
	if err := q.flags(cmd,
		flagText{flag: "organization", title: "GitHub organization", example: "acme", check: needed},
		flagText{flag: "name", title: "Name of the App", about: "No other App on GitHub may have it.", example: "acme-runners", check: needed},
		flagText{flag: "homepage", title: "Homepage", about: "Says what the App is for.", example: "https://acme.example.com", check: webAddress},
		flagText{flag: "repository", title: "Repositories", about: "Without the owner, and with commas between them.", example: "storefront,checkout", check: repositories},
	); err != nil {
		return nil, err
	}
	if err := askPermissions(q, cmd); err != nil {
		return nil, err
	}
	if err := askRing(q, cmd); err != nil {
		return nil, err
	}
	return args, q.flags(cmd,
		flagText{flag: "signer", title: "Who may sign with the key", about: "An IAM member, such as the broker's service account. Leave it empty to change nobody's access.", example: "serviceAccount:broker@acme-prod.iam.gserviceaccount.com"},
		flagText{flag: "namespace", title: "Namespace of the VaultPolicy", about: "Leave it empty to have none in it."},
	)
}

func repositories(list string) error {
	role := github.Role{App: &github.App{Credential: "app", Repositories: strings.Split(list, ","), Permissions: map[string]string{"metadata": "read"}}}
	return role.Validate()
}

// askPermissions has a list to check them in, and then asks for the level of each.
func askPermissions(q *questions, cmd *cobra.Command) error {
	if cmd.Flags().Changed("permission") {
		return nil
	}
	const other = "Others, by name"
	// Every App can read metadata.
	names := slices.DeleteFunc(github.Permissions(), func(name string) bool { return name == "metadata" })
	var chosen []string
	if err := q.ask(cmd.Context(), huh.NewMultiSelect[string]().Title("What else may the App use?").Description("It can read metadata. Space checks one, and / searches.").
		Options(huh.NewOptions(append(names, other)...)...).Height(permissionsShown).Value(&chosen)); err != nil {
		return err
	}
	if slices.Contains(chosen, other) {
		more, err := askOtherPermissions(q, cmd)
		if err != nil {
			return err
		}
		chosen = append(slices.DeleteFunc(chosen, func(name string) bool { return name == other }), more...)
		slices.Sort(chosen)
		chosen = slices.Compact(chosen)
	}
	given := []string{"metadata=read"}
	levels := make([]string, len(chosen))
	var fields []huh.Field
	for i, name := range chosen {
		can := github.PermissionLevels(name)
		if can == nil {
			can = []string{"read", "write", "admin"}
		}
		if levels[i] = can[0]; len(can) > 1 {
			fields = append(fields, huh.NewSelect[string]().Title(name).Options(huh.NewOptions(can...)...).Inline(true).Value(&levels[i]))
		}
	}
	if len(fields) > 0 {
		q.say(terminalui.Title.Render("What may it do with each?"))
		if err := q.ask(cmd.Context(), fields...); err != nil {
			return err
		}
	}
	for i, name := range chosen {
		given = append(given, name+"="+levels[i])
	}
	q.done(given...)
	return q.set(cmd, "permission", strings.Join(given, ","))
}

// askOtherPermissions is for those that GitHub has and does not document.
func askOtherPermissions(q *questions, cmd *cobra.Command) ([]string, error) {
	list := ""
	err := q.texts(cmd.Context(), text{title: "Names of the others", about: "With commas between them. GitHub refuses the App if it does not know one.", example: "repository_projects", answer: &list, check: func(list string) error {
		permissions := map[string]string{}
		for _, name := range strings.Split(list, ",") {
			permissions[name] = "read"
			if levels := github.PermissionLevels(name); levels != nil {
				permissions[name] = levels[0]
			}
		}
		_, err := github.CheckPermissions(permissions)
		return errors.Join(err, (&github.Role{App: &github.App{Credential: "app", Repositories: []string{"one"}, Permissions: permissions}}).Validate())
	}})
	return slices.DeleteFunc(strings.Split(list, ","), func(name string) bool { return name == "metadata" }), err
}

func askRing(q *questions, cmd *cobra.Command) error {
	if cmd.Flags().Changed("key-ring") {
		return nil
	}
	project, err := gcloudProject()
	if err != nil {
		return err
	}
	location, ring := "", newRing
	part := func(value string) error {
		if value == "" || strings.ContainsAny(value, "/ ") {
			return errors.New("a name is needed, without spaces or /")
		}
		return nil
	}
	if err := q.texts(cmd.Context(),
		text{title: "Google Cloud project for the App's key", example: "acme-prod", answer: &project, check: part},
		text{title: "Location of the key", about: "A key can never move or be deleted.", example: "europe-west1", answer: &location, check: part},
		text{title: "Key ring", about: "It is made if it is not there.", answer: &ring, check: part},
	); err != nil {
		return err
	}
	return q.set(cmd, "key-ring", fmt.Sprintf("projects/%s/locations/%s/keyRings/%s", project, location, ring))
}

// gcloudProject is the one that gcloud uses here, or empty.
func gcloudProject() (string, error) {
	if project := os.Getenv("CLOUDSDK_CORE_PROJECT"); project != "" {
		return project, nil
	}
	folder := os.Getenv("CLOUDSDK_CONFIG")
	if folder == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		folder = filepath.Join(home, ".config", "gcloud")
	}
	name := os.Getenv("CLOUDSDK_ACTIVE_CONFIG_NAME")
	if name == "" {
		active, err := os.ReadFile(filepath.Join(folder, "active_config"))
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		name = strings.TrimSpace(string(active))
	}
	settings, err := os.ReadFile(filepath.Join(folder, "configurations", "config_"+name))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if found := projectLine.FindSubmatch(settings); found != nil {
		return string(found[1]), nil
	}
	return "", nil
}

func webAddress(address string) error {
	if u, err := url.Parse(address); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("an address is needed, such as https://acme.example.com")
	}
	return nil
}

func (f *secretFlags) askGitHubClient(q *questions, cmd *cobra.Command, args []string) ([]string, error) {
	if err := q.flags(cmd,
		flagText{flag: "organization", title: "GitHub organization", example: "acme", check: needed},
		flagText{flag: "name", title: "Name of the App", about: "People see it when they sign in. No other App on GitHub may have it.", example: "Acme", check: needed},
		flagText{flag: "homepage", title: "Homepage", about: "Address of what they sign in to.", example: "https://acme.example.com", check: webAddress},
		flagText{flag: "callback", title: "Callbacks", about: "Where GitHub sends people back to, with commas between them.", example: "https://acme.example.com/callback", check: func(list string) error {
			for _, address := range strings.Split(list, ",") {
				if err := webAddress(address); err != nil {
					return err
				}
			}
			return nil
		}},
	); err != nil {
		return nil, err
	}
	return args, f.ask(q, cmd)
}

func (f *secretFlags) askGoogleClient(q *questions, cmd *cobra.Command, args []string) ([]string, error) {
	project, err := gcloudProject()
	if err != nil {
		return nil, err
	}
	if err := q.flags(cmd,
		flagText{flag: "project", title: "Google Cloud project", example: "acme-prod", suggested: project, check: needed},
		flagText{flag: "name", title: "Name of the client", about: "Only the console shows it.", suggested: "Access broker", check: needed},
		flagText{flag: "redirect", title: "Redirect URI", about: "The broker's address, with /callback.", example: "https://access.example.com/callback", check: webAddress},
	); err != nil {
		return nil, err
	}
	return args, f.ask(q, cmd)
}

func (f *secretFlags) askSigningKey(q *questions, cmd *cobra.Command, args []string) ([]string, error) {
	return args, f.ask(q, cmd)
}

// ask finds out where the secret goes. Only a new file needs a name for its Secret.
func (f *secretFlags) ask(q *questions, cmd *cobra.Command) error {
	if err := q.flags(cmd, flagText{flag: "secret-file", title: "File for the secret", about: "A Kubernetes Secret that SOPS encrypts, by the rules of the .sops.yaml above it. It is made if it is not there.", suggested: "secrets.enc.yaml", check: needed, path: true}); err != nil || f.file.Exists() {
		return err
	}
	return q.flags(cmd,
		flagText{flag: "secret-name", title: "Name of the new Secret", example: "telltale-access", check: needed},
		flagText{flag: "secret-namespace", title: "Namespace of the new Secret", example: "telltale-access", check: needed},
	)
}
