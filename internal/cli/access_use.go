package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/credential"
)

// ExitError is a command that ran and failed, whose exit code is telltale's too.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("the command exited with code %d", e.Code) }

// variableFlag names the variables of credentials that have none of their own.
func variableFlag(cmd *cobra.Command) *[]string {
	return cmd.Flags().StringArray("variable", nil, "Variable for the credential of a role that has no name of its own, such as an oidc one: NAME for the only role, or role=NAME (repeatable)")
}

// variablesOf reads what variableFlag was given, by role.
func variablesOf(given, roles []string) (map[string]string, error) {
	named := map[string]string{}
	for _, one := range given {
		role, name, apart := strings.Cut(one, "=")
		if !apart {
			if len(roles) > 1 {
				return nil, fmt.Errorf("say whose credential the variable %s gets, such as --variable %s=%s", one, roles[0], one)
			}
			role, name = roles[0], one
		}
		if !slices.Contains(roles, role) {
			return nil, fmt.Errorf("--variable %s: %s is not one of the roles that you gave", one, role)
		}
		if named[role] != "" {
			return nil, fmt.Errorf("the role %s has two variables", role)
		}
		if err := credential.CheckVariable(name); err != nil {
			return nil, err
		}
		named[role] = name
	}
	return named, nil
}

func (a accessSignIn) exec() *cobra.Command {
	var variables *[]string
	cmd := &cobra.Command{
		Use: "exec <role>... -- <command> [arguments]", Short: "Run one command with the credentials of roles that you have",
		Long: "Run one command with the credentials of roles that you have. Ask for the roles first.\n\n" +
			"With `install`, the command gets one credential of each role, mostly for up to 15 minutes. With `remote-proxy`, it gets an address on this machine and a key for it, which work for as long as the command runs and the grant lasts. It does not run unless you have every role. Its exit code is telltale's.",
		Example: "  telltale access exec inventory-cli -- aws ec2 describe-instances\n  telltale access exec inspect-orders inventory-cli -- ./compare.sh",
		Args: func(cmd *cobra.Command, args []string) error {
			if dash := cmd.ArgsLenAtDash(); dash < 1 || len(args) <= dash {
				return errors.New("give one or more roles, then -- and the command, such as: telltale access exec inventory-cli -- aws ec2 describe-instances")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			dash := cmd.ArgsLenAtDash()
			named, err := variablesOf(*variables, args[:dash])
			if err != nil {
				return err
			}
			issued, err := a.credentials(cmd.Context(), args[:dash])
			if err != nil {
				return err
			}
			var between *relay
			defer func() {
				if between != nil {
					_ = between.close()
				}
			}()
			err = runWith(cmd, issued, credential.Options{Variables: named, Relay: func(role string, session credential.Session) (credential.Session, error) {
				if between == nil {
					if between, err = newRelay(a.renew, a.gateway); err != nil {
						return session, err
					}
				}
				at := slices.IndexFunc(issued, func(one credential.Issued) bool { return one.Role == role })
				return between.add(role, session, issued[at].Expires), nil
			}}, args[dash:])
			// The command has said what was wrong, unless there is more than that.
			if _, alone := err.(*ExitError); alone {
				cmd.SilenceErrors, cmd.SilenceUsage = true, true
			}
			return err
		},
	}
	variables = variableFlag(cmd)
	return cmd
}

func (a accessSignIn) env() *cobra.Command {
	var variables *[]string
	cmd := &cobra.Command{
		Use: "env <role>...", Short: "Print the credentials of roles that you have, as environment variables for a shell", Args: cobra.MinimumNArgs(1),
		Long:    "Print the credentials of roles that you have as environment variables for a shell. They end after up to 15 minutes, and whatever that shell starts can use them: prefer `telltale access exec`.",
		Example: `  eval "$(telltale access env inventory-cli)"`,
		RunE: func(cmd *cobra.Command, args []string) error {
			named, err := variablesOf(*variables, args)
			if err != nil {
				return err
			}
			issued, err := a.credentials(cmd.Context(), args)
			if err != nil {
				return err
			}
			made, err := install(issued, credential.Options{Variables: named})
			if err != nil {
				return err
			}
			if len(made.files) > 0 {
				names := strings.Join(args, " ")
				return errors.Join(fmt.Errorf("the credential of %s does not fit in environment variables: use telltale access exec %s -- <command>", names, names), made.release())
			}
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), made.script()); err != nil {
				return err
			}
			for _, one := range issued {
				if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "The credential of %s ends at %s\n", one.Role, one.Expires.Local().Format("15:04")); err != nil {
					return err
				}
			}
			return nil
		},
	}
	variables = variableFlag(cmd)
	return cmd
}

// credentials are new ones of the person's grants of roles, or none where one of
// the roles gives none.
func (a accessSignIn) credentials(ctx context.Context, roles []string) ([]credential.Issued, error) {
	client, err := a.client(ctx)
	if err != nil {
		return nil, err
	}
	grants, err := client.Grants(ctx)
	if err != nil {
		return nil, err
	}
	var missing []error
	chosen := make([]api.Grant, len(roles))
	for i, role := range roles {
		if slices.Contains(roles[:i], role) {
			return nil, fmt.Errorf("the role %s is there twice", role)
		}
		if chosen[i], err = usable(grants, role); err != nil {
			missing = append(missing, err)
		}
	}
	if len(missing) > 0 {
		return nil, errors.Join(missing...)
	}
	var issued []credential.Issued
	for _, grant := range chosen {
		one, err := client.Credential(ctx, grant.ID)
		if err != nil {
			return nil, errors.Join(fmt.Errorf("role %s: %w", grant.Role, err), discard(issued))
		}
		issued = append(issued, one)
	}
	return issued, nil
}

// renew is a new credential of one role, of whichever grant of it lasts longest now.
func (a accessSignIn) renew(ctx context.Context, role string) (credential.Issued, error) {
	issued, err := a.credentials(ctx, []string{role})
	if err != nil {
		return credential.Issued{}, err
	}
	return issued[0], nil
}

// discard releases credentials that no command gets. Those that cannot be used
// for want of something else are released all the same, which is all that counts.
func discard(issued []credential.Issued) error {
	var errs []error
	for _, one := range issued {
		installer, err := access.Installer(one.Type)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if installation, _ := installer.Install([]credential.Issued{one}, credential.Options{Lookup: os.LookupEnv, Transport: http.DefaultTransport}); installation != nil && installation.Release != nil {
			errs = append(errs, (&environment{releases: []func(context.Context) error{installation.Release}}).release())
		}
	}
	return errors.Join(errs...)
}

// usable is the grant of a role that lasts longest, of those that this device can
// use.
func usable(grants []api.Grant, role string) (api.Grant, error) {
	of := slices.DeleteFunc(slices.Clone(grants), func(grant api.Grant) bool { return grant.Role != role })
	here := slices.DeleteFunc(slices.Clone(of), func(grant api.Grant) bool { return !given(grant) || !grant.ThisDevice || grant.Changed })
	if len(here) == 0 {
		return api.Grant{}, whyUnusable(role, of)
	}
	return slices.MaxFunc(here, func(a, b api.Grant) int { return a.Ends.Compare(b.Ends) }), nil
}

// given is whether a grant gives a command something to use somewhere.
func given(grant api.Grant) bool { return opens(grant) && grant.State.Usable() }

func opens(grant api.Grant) bool {
	if grant.Opens == nil {
		return grant.Access == credential.Install
	}
	return *grant.Opens
}

// outdated is whether it did, until its role became another.
func outdated(grant api.Grant) bool { return grant.Changed && grant.State.Usable() }

// whyUnusable says why no grant of a role is of use here, and what to do.
func whyUnusable(role string, grants []api.Grant) error {
	ask := fmt.Sprintf("telltale access request %s --duration 15m", role)
	some := func(is func(api.Grant) bool) bool { return slices.ContainsFunc(grants, is) }
	switch {
	case some(func(grant api.Grant) bool { return grant.ThisDevice && outdated(grant) }):
		return fmt.Errorf("the role %s has changed since you asked for it, so your grant gives no credential; ask for it again: %s", role, ask)
	case some(func(grant api.Grant) bool { return grant.ThisDevice && grant.State == broker.Requested }):
		return fmt.Errorf("your request for %s is not approved yet; `telltale access status` shows it", role)
	case some(func(grant api.Grant) bool {
		return !grant.ThisDevice && (given(grant) || outdated(grant) || grant.State == broker.Requested)
	}):
		return fmt.Errorf("you asked for %s on another device, and only that one can use it; ask for it on this one: %s", role, ask)
	case len(grants) > 0:
		return fmt.Errorf("your grant of %s is for %s, which gives a command nothing to use yet; `telltale access list --json` shows what the role opens; to ask for that: %s", role, grants[0].Access, ask)
	}
	return fmt.Errorf("you do not have the role %s now; ask for it first: %s", role, ask)
}

// runWith runs a command that has credentials in its environment, and nowhere
// else once it is over.
func runWith(cmd *cobra.Command, issued []credential.Issued, options credential.Options, args []string) (err error) {
	made, err := install(issued, options)
	if err != nil {
		return err
	}
	defer func() {
		// The command has run, and how it ended is what counts.
		if left := made.release(); left != nil {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %v\n", left)
		}
	}()
	remove, err := made.write()
	if err != nil {
		return err
	}
	defer func() {
		// ExitError has to stay as it is where nothing else went wrong.
		if left := remove(); left != nil {
			err = errors.Join(err, left)
		}
	}()
	command := exec.Command(args[0], args[1:]...)
	command.Stdin, command.Stdout, command.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	command.Env = made.over(os.Environ())
	code, err := runForeground(cmd.Context(), command)
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// runForeground gives a command the terminal until it ends by itself. Ctrl+C and
// Ctrl+\ go to the command too, which may do something else with them than end.
func runForeground(ctx context.Context, command *exec.Cmd) (int, error) {
	keys := []os.Signal{os.Interrupt, syscall.SIGQUIT}
	stops := append(keys, syscall.SIGTERM, syscall.SIGHUP)
	// This takes them from telltale's own shutdown, which would end it first.
	signal.Reset(stops...)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, stops...)
	defer signal.Stop(signals)
	if err := command.Start(); err != nil {
		return 0, err
	}
	ended := make(chan error, 1)
	go func() { ended <- command.Wait() }()
	cancelled := ctx.Done()
	for {
		select {
		case sent := <-signals:
			if !slices.Contains(keys, sent) {
				_ = command.Process.Signal(sent)
			}
		case <-cancelled:
			cancelled = nil
			_ = command.Process.Signal(syscall.SIGTERM)
		case err := <-ended:
			exit, failed := errors.AsType[*exec.ExitError](err)
			if !failed {
				return 0, err
			}
			if status, known := exit.Sys().(syscall.WaitStatus); known && status.Signaled() {
				return 128 + int(status.Signal()), nil
			}
			return exit.ExitCode(), nil
		}
	}
}
