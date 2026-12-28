package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/internal/githubpin"
)

// newPinCommand is `access policies pin`. github is made only when the command runs.
func newPinCommand(github func(context.Context) githubpin.Lookup) *cobra.Command {
	var check, update bool
	cmd := &cobra.Command{
		Use: "pin <path>...", Short: "Write the IDs of GitHub organizations and repositories next to their names", Args: cobra.MinimumNArgs(1),
		Long: `Looks up the GitHub organizations and repositories that policies and settings name, and writes their IDs next to the names. A job must then have both. Somebody else can take a name that was given up, and never its ID.

It reads YAML, JSON, Cedar and TOML files, and those of a directory: the claims repository and repository_owner under require and claims, subjects that begin with repo:, and conditions in Cedar that compare the claims with ==. The rest of a file stays as it is. No file is changed if any of them has a problem.

It uses GH_TOKEN, GITHUB_TOKEN or the login of gh, which has to see private repositories. If a name has the ID of something else than GitHub says now, it stops. Find out why before you use --update.`,
		Example: `  telltale access policies pin broker.yaml policies/
  telltale access policies pin --check .`,
		RunE: func(cmd *cobra.Command, args []string) error {
			files, err := pinnable(args)
			if err != nil {
				return err
			}
			return pinFiles(cmd, remembered(github(cmd.Context())), files, check, update)
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "Change nothing, and fail if an ID is missing or another")
	cmd.Flags().BoolVar(&update, "update", false, "Replace the ID of a name that is something else now")
	cmd.MarkFlagsMutuallyExclusive("check", "update")
	return cmd
}

func pinFiles(cmd *cobra.Command, lookup githubpin.Lookup, files []string, check, update bool) error {
	say := tell(cmd)
	written := map[string][]byte{}
	var errs []error
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		out, changes, err := githubpin.Pin(cmd.Context(), lookup, file, text)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, change := range changes {
			at := fmt.Sprintf("%s:%d: %s", file, change.Line, change.Name)
			switch {
			case change.Conflicts() && !update:
				errs = append(errs, fmt.Errorf("%s has the ID %s here and %s on GitHub: somebody else may have the name now", at, change.Old, change.New))
			case check:
				errs = append(errs, fmt.Errorf("%s has no ID here, and is %s on GitHub", at, change.New))
			default:
				say("%s is %s", at, change.New)
			}
		}
		if len(changes) > 0 {
			written[file] = out
		}
	}
	if len(errs) > 0 {
		return errors.Join(append(errs, errors.New("nothing was changed"))...)
	}
	for _, file := range files {
		if out, ok := written[file]; ok {
			// The file is there, so it keeps its mode.
			if err := os.WriteFile(file, out, 0o644); err != nil {
				return err
			}
		}
	}
	if len(written) == 0 {
		say("Every name has its ID.")
	}
	return nil
}

// pinnable are the files of paths. Those of a directory are the ones that can have names.
func pinnable(paths []string) ([]string, error) {
	var files []string
	for _, path := range paths {
		err := filepath.WalkDir(path, func(file string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if name := entry.Name(); file != path && (strings.HasPrefix(name, ".") || name == "node_modules") {
					return filepath.SkipDir
				}
				return nil
			}
			if file == path || slices.Contains([]string{".yaml", ".yml", ".cedar", ".toml"}, filepath.Ext(file)) {
				files = append(files, file)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

// remembered asks for each name once.
func remembered(lookup githubpin.Lookup) githubpin.Lookup {
	type answer struct {
		id  string
		err error
	}
	known := map[string]answer{}
	return func(ctx context.Context, name string) (string, error) {
		if _, ok := known[name]; !ok {
			id, err := lookup(ctx, name)
			known[name] = answer{id, err}
		}
		return known[name].id, known[name].err
	}
}

func gitHubLookup(ctx context.Context) githubpin.Lookup {
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		token = os.Getenv("GITHUB_TOKEN")
	}
	if token == "" {
		// Without gh or its login, public names can still be found.
		if out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com").Output(); err == nil {
			token = strings.TrimSpace(string(out))
		}
	}
	return githubpin.GitHub{API: "https://api.github.com", Token: token, Transport: silentTransport()}.ID
}
