package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/flanksource/clicky/rpc"
	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/session"
	"github.com/flanksource/telltale/pkg/datadir"
)

// brokerVariable names the broker to sign in to, for who has never done so.
const brokerVariable = "TELLTALE_ACCESS_BROKER"

// accessSignIn is how the access commands act as the person at this device.
type accessSignIn struct {
	session func() (*session.Session, error)
	browse  func(page string) error
	// poll is how often a request that waits is looked at.
	poll time.Duration
	// gateway reaches the access gateway.
	gateway http.RoundTripper
}

func defaultAccessSignIn() accessSignIn {
	return accessSignIn{gateway: http.DefaultTransport, browse: rpc.OpenBrowser, poll: 5 * time.Second, session: func() (*session.Session, error) {
		dir, err := datadir.Config()
		if err != nil {
			return nil, err
		}
		return session.New(session.Options{Secrets: session.Default(filepath.Join(dir, "access-session.json")), Lock: filepath.Join(dir, "access-session.lock")}), nil
	}}
}

// commands are those that need the person's sign-in.
func (a accessSignIn) commands() []*cobra.Command {
	commands := []*cobra.Command{a.login(), a.list(), a.request(), a.exec(), a.env(), a.status(), a.revoke()}
	for _, command := range commands {
		inTerminal(command, "acts as the person signed in on this device")
	}
	return commands
}

// inTerminal refuses to run a command for `serve`, which can run any that it has a
// route for: whoever reaches it need not be the person at this device.
func inTerminal(command *cobra.Command, why string) *cobra.Command {
	run := command.RunE
	command.RunE = func(cmd *cobra.Command, args []string) error {
		if _, remote := rpc.RequestFromContext(cmd.Context()); remote {
			return fmt.Errorf("%s %s: run it in a terminal there", cmd.CommandPath(), why)
		}
		return run(cmd, args)
	}
	return command
}

func (a accessSignIn) client(ctx context.Context) (*api.Client, error) {
	signedIn, err := a.session()
	if err != nil {
		return nil, err
	}
	return signedIn.Client(ctx)
}

func (a accessSignIn) login() *cobra.Command {
	var address string
	cmd := &cobra.Command{
		Use: "login", Short: "Sign in with your browser, for up to 12 hours", Args: cobra.NoArgs,
		Long:    "Sign in with your browser, for up to 12 hours. The sign-in belongs to this device. Name the broker the first time, with --broker or " + brokerVariable + "; after that, the last one is used.",
		Example: "  telltale access login --broker https://access.example.com",
		RunE: func(cmd *cobra.Command, _ []string) error {
			signingIn, err := a.session()
			if err != nil {
				return err
			}
			if address == "" {
				address = os.Getenv(brokerVariable)
			}
			if address == "" {
				if address, err = signingIn.Broker(cmd.Context()); err != nil {
					return err
				}
			}
			if address == "" {
				return fmt.Errorf("name your broker with --broker or %s, such as https://access.example.com", brokerVariable)
			}
			address = strings.TrimSuffix(address, "/")
			if err := signingIn.Login(cmd.Context(), address, func(page string) error {
				note := "If your browser does not open, go to:"
				if err := a.browse(page); err != nil {
					note = "Your browser could not be opened. Go to:"
				}
				_, err := fmt.Fprintf(cmd.ErrOrStderr(), "%s\n\n%s\n\n", note, page)
				return err
			}); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.ErrOrStderr(), "Signed in to %s\n", address)
			return err
		},
	}
	cmd.Flags().StringVar(&address, "broker", "", "Address of the access broker (default: "+brokerVariable+", then the last one)")
	return cmd
}

func (a accessSignIn) list() *cobra.Command {
	return &cobra.Command{
		Use: "list", Short: "List the roles you can have, with how each is approved and delivered", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.client(cmd.Context())
			if err != nil {
				return err
			}
			roles, err := client.Roles(cmd.Context())
			if err != nil {
				return err
			}
			return printRecords(cmd, roles)
		},
	}
}

// printGrants shows when each ends by the clock of who reads it.
func printGrants(cmd *cobra.Command, grants []api.Grant) error {
	for i := range grants {
		grants[i].Ends = grants[i].Ends.Local()
	}
	return printRecords(cmd, grants)
}

// wait gives a grant once everybody has agreed.
func (a accessSignIn) wait(cmd *cobra.Command, client *api.Client, grant api.Grant) (api.Grant, error) {
	if grant.State == broker.Requested {
		var needs []string
		if grant.Confirms {
			needs = append(needs, "your passkey")
		}
		if grant.Approves {
			needs = append(needs, "somebody else's approval")
		}
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Waiting for %s until %s. Nobody can give that yet, so the request ends then. To take it back: telltale access revoke %s\n", strings.Join(needs, " and "), grant.Ends.Local().Format("15:04"), grant.ID); err != nil {
			return grant, err
		}
	}
	for away := false; grant.State == broker.Requested; {
		select {
		case <-cmd.Context().Done():
			return grant, fmt.Errorf("stopped waiting, and the request stays open: %w", context.Cause(cmd.Context()))
		case <-time.After(a.poll):
		}
		next, err := client.Grant(cmd.Context(), grant.ID)
		switch {
		case err == nil:
			grant, away = next, false
		case cmd.Context().Err() != nil:
		case !errors.Is(err, api.ErrUnavailable):
			return grant, fmt.Errorf("the request stays open, but looking at it failed: %w", err)
		case !time.Now().Before(grant.Ends):
			return grant, fmt.Errorf("the request for %s is over, and what became of it is not known: %w", grant.Role, err)
		case !away:
			away = true
			if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Still waiting, though the broker does not answer now: %v\n", err); err != nil {
				return grant, err
			}
		}
	}
	if grant.State != broker.Approved && grant.State != broker.Active {
		return grant, fmt.Errorf("the request for %s is %s", grant.Role, grant.State)
	}
	return grant, nil
}
