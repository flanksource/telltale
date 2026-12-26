package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
)

// ExitError is a command that ran and failed, whose exit code is telltale's too.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("the command exited with code %d", e.Code) }

// awsOthers are the ways that an AWS tool finds other credentials than those of
// the grant. Some prefer a profile to the keys beside it.
var awsOthers = []string{
	"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_ROLE_ARN", "AWS_ROLE_SESSION_NAME", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_CONTAINER_CREDENTIALS_FULL_URI",
	"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_AUTHORIZATION_TOKEN", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", "AWS_SECURITY_TOKEN", "AWS_BEARER_TOKEN_BEDROCK",
}

// variable is one of an environment.
type variable struct{ name, value string }

func awsVariables(made *api.AWS) []variable {
	return []variable{
		{"AWS_ACCESS_KEY_ID", made.AccessKeyID}, {"AWS_SECRET_ACCESS_KEY", made.SecretAccessKey}, {"AWS_SESSION_TOKEN", made.SessionToken},
		{"AWS_REGION", made.Region}, {"AWS_DEFAULT_REGION", made.Region},
	}
}

// awsScript sets them in a shell.
func awsScript(made *api.AWS) string {
	lines := []string{"unset " + strings.Join(awsOthers, " ")}
	for _, one := range awsVariables(made) {
		lines = append(lines, "export "+one.name+"='"+strings.ReplaceAll(one.value, "'", `'\''`)+"'")
	}
	return strings.Join(lines, "\n")
}

func (a accessSignIn) exec() *cobra.Command {
	return &cobra.Command{
		Use: "exec <role> -- <command> [arguments]", Short: "Run one command with the credential of a role that you have",
		Long: "Run one command with the credential of a role that you have, which allows `install`. Ask for the role first, with --access install unless that is its default.\n\n" +
			"The command gets one credential, for up to 15 minutes and never longer than the grant. Its exit code is telltale's.",
		Example: "  telltale access exec inventory-cli -- aws ec2 describe-instances",
		Args: func(cmd *cobra.Command, args []string) error {
			if cmd.ArgsLenAtDash() != 1 || len(args) < 2 {
				return errors.New("give a role, then -- and the command, such as: telltale access exec inventory-cli -- aws ec2 describe-instances")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			made, err := a.credential(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			err = runWith(cmd, made, args[1:])
			// The command has said what was wrong, unless there is more than that.
			if _, alone := err.(*ExitError); alone {
				cmd.SilenceErrors, cmd.SilenceUsage = true, true
			}
			return err
		},
	}
}

func (a accessSignIn) env() *cobra.Command {
	return &cobra.Command{
		Use: "env <role>", Short: "Print the credential of a role that you have, as environment variables for a shell", Args: cobra.ExactArgs(1),
		Long:    "Print the credential of a role that you have, which allows `install`, as environment variables for a shell. It ends after up to 15 minutes, and whatever that shell starts can use it: prefer `telltale access exec`.",
		Example: `  eval "$(telltale access env inventory-cli)"`,
		RunE: func(cmd *cobra.Command, args []string) error {
			made, err := a.credential(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if made.AWS == nil {
				return fmt.Errorf("the credential of %s does not fit in environment variables: use telltale access exec %s -- <command>", made.Role, made.Role)
			}
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), awsScript(made.AWS)); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.ErrOrStderr(), "The credential of %s ends at %s\n", made.Role, made.Expires.Local().Format("15:04"))
			return err
		},
	}
}

// credential is a new one of the person's grant of a role: of the one that lasts
// longest, where there are more.
func (a accessSignIn) credential(ctx context.Context, role string) (*api.Credential, error) {
	client, err := a.client(ctx)
	if err != nil {
		return nil, err
	}
	grants, err := client.Grants(ctx)
	if err != nil {
		return nil, err
	}
	grants = slices.DeleteFunc(grants, func(grant api.Grant) bool { return grant.Role != role })
	usable := slices.DeleteFunc(slices.Clone(grants), func(grant api.Grant) bool {
		return grant.Access != access.Install || grant.State != broker.Approved && grant.State != broker.Active
	})
	if len(usable) == 0 {
		ask := fmt.Sprintf("telltale access request %s --access install --duration 15m", role)
		switch {
		case slices.ContainsFunc(grants, func(grant api.Grant) bool { return grant.State == broker.Requested }):
			return nil, fmt.Errorf("your request for %s is not approved yet; `telltale access status` shows it", role)
		case len(grants) > 0:
			return nil, fmt.Errorf("your grant of %s is for %s, which gives its credential to no command; if the role allows install, ask for that: %s", role, grants[0].Access, ask)
		}
		return nil, fmt.Errorf("you do not have the role %s now; ask for it first: %s", role, ask)
	}
	longest := slices.MaxFunc(usable, func(a, b api.Grant) int { return a.Ends.Compare(b.Ends) })
	made, err := client.Credential(ctx, longest.ID)
	if err != nil {
		return nil, err
	}
	return &made, nil
}

// runWith runs a command that has a credential in its environment, and nowhere
// else once it is over.
func runWith(cmd *cobra.Command, made *api.Credential, args []string) (err error) {
	set, others := []variable(nil), []string(nil)
	switch {
	case made.AWS != nil:
		set, others = awsVariables(made.AWS), awsOthers
	case made.Kubernetes != nil:
		// kubectl reads no token from its environment.
		dir, file, failed := kubeconfig(made.Kubernetes)
		if failed != nil {
			return failed
		}
		defer func() {
			if left := os.RemoveAll(dir); left != nil {
				err = errors.Join(err, fmt.Errorf("the credential is still on disk: %w", left))
			}
		}()
		set = []variable{{"KUBECONFIG", file}}
	default:
		return fmt.Errorf("the credential of %s is of a kind that this telltale does not know: update it", made.Role)
	}
	command := exec.Command(args[0], args[1:]...)
	command.Stdin, command.Stdout, command.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	command.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(others, name)
	})
	for _, one := range set {
		command.Env = append(command.Env, one.name+"="+one.value)
	}
	code, err := runForeground(cmd.Context(), command)
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}

// runForeground gives a command the terminal until it ends by itself. Ctrl+C
// goes to the command too, which may do something else with it than end.
func runForeground(ctx context.Context, command *exec.Cmd) (int, error) {
	stops := []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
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
			if sent != os.Interrupt {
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

// kubeconfig writes one for a cluster alone, in a directory of its own.
func kubeconfig(made *api.Kubernetes) (dir, file string, err error) {
	dir, err = os.MkdirTemp("", "telltale-access-")
	if err != nil {
		return "", "", err
	}
	file = filepath.Join(dir, "kubeconfig")
	config := clientcmdapi.NewConfig()
	config.Clusters[made.Cluster] = &clientcmdapi.Cluster{Server: made.Server, CertificateAuthorityData: []byte(made.CA)}
	config.AuthInfos["telltale"] = &clientcmdapi.AuthInfo{Token: made.Token}
	config.Contexts[made.Cluster] = &clientcmdapi.Context{Cluster: made.Cluster, AuthInfo: "telltale"}
	config.CurrentContext = made.Cluster
	if err := clientcmd.WriteToFile(*config, file); err != nil {
		return "", "", errors.Join(fmt.Errorf("write a kubeconfig: %w", err), os.RemoveAll(dir))
	}
	return dir, file, nil
}
