package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/clicky/rpc"
	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/pkg/access"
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
}

func defaultAccessSignIn() accessSignIn {
	return accessSignIn{browse: rpc.OpenBrowser, poll: 5 * time.Second, session: func() (*session.Session, error) {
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
		run := command.RunE
		command.RunE = func(cmd *cobra.Command, args []string) error {
			// `serve` can run any command that it has a route for, and whoever
			// reaches it need not be the person who signed in here.
			if _, remote := rpc.RequestFromContext(cmd.Context()); remote {
				return fmt.Errorf("%s acts as the person signed in on this device: run it in a terminal there", cmd.CommandPath())
			}
			return run(cmd, args)
		}
	}
	return commands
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

func (a accessSignIn) request() *cobra.Command {
	var wish api.Wish
	var duration time.Duration
	var mode string
	cmd := &cobra.Command{
		Use: "request <role>", Short: "Ask for a role, and wait for approval if it needs one", Args: cobra.ExactArgs(1),
		Long:    "Ask for a role, and wait for approval if it needs one.",
		Example: `  telltale access request inspect-orders --duration 20m --reason "Trace order 1042"`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if duration < time.Minute || duration%time.Minute != 0 {
				return fmt.Errorf("--duration must be in whole minutes, such as 20m, not %s", duration)
			}
			wish.Minutes, wish.Access = int64(duration/time.Minute), access.Access(mode)
			client, err := a.client(cmd.Context())
			if err != nil {
				return err
			}
			roles, err := client.Roles(cmd.Context())
			if err != nil {
				return err
			}
			at := slices.IndexFunc(roles, func(role access.Explanation) bool { return role.Role == args[0] })
			if at < 0 {
				return fmt.Errorf("there is no role %q for you; `telltale access list` shows those you can have", args[0])
			}
			wish.Policy, wish.Role = roles[at].Policy, roles[at].Role
			grant, err := client.Request(cmd.Context(), wish)
			if err != nil {
				return err
			}
			if grant, err = a.wait(cmd, client, grant); err != nil {
				return err
			}
			return printGrants(cmd, []api.Grant{grant})
		},
	}
	cmd.Flags().DurationVar(&duration, "duration", 0, "How long you need it, up to the role's maxDuration")
	cmd.Flags().StringVar(&wish.Reason, "reason", "", "Why you need it (required unless approval is auto)")
	cmd.Flags().StringVar(&mode, "access", "", "How it reaches your tools: remote-proxy, local-proxy, install or install-auto (default: the role's first)")
	if err := cmd.MarkFlagRequired("duration"); err != nil {
		panic(err)
	}
	return cmd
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
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Waiting for %s until %s. To take the request back: telltale access revoke %s\n", strings.Join(needs, " and "), grant.Ends.Local().Format("15:04"), grant.ID); err != nil {
			return grant, err
		}
	}
	for grant.State == broker.Requested {
		select {
		case <-cmd.Context().Done():
			return grant, fmt.Errorf("stopped waiting, and the request stays open: %w", context.Cause(cmd.Context()))
		case <-time.After(a.poll):
		}
		next, err := client.Grant(cmd.Context(), grant.ID)
		if err != nil {
			return grant, fmt.Errorf("the request stays open, but looking at it failed: %w", err)
		}
		grant = next
	}
	if grant.State != broker.Approved && grant.State != broker.Active {
		return grant, fmt.Errorf("the request for %s is %s", grant.Role, grant.State)
	}
	return grant, nil
}

func (a accessSignIn) status() *cobra.Command {
	return &cobra.Command{
		Use: "status", Short: "Show your grants and requests, and when each ends", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.client(cmd.Context())
			if err != nil {
				return err
			}
			grants, err := client.Grants(cmd.Context())
			if err != nil {
				return err
			}
			return printGrants(cmd, grants)
		},
	}
}

func (a accessSignIn) revoke() *cobra.Command {
	return &cobra.Command{
		Use: "revoke <role>", Short: "End your grants and requests of a role early", Args: cobra.ExactArgs(1),
		Long: "End your grants and requests of a role early. Give the ID of one to end only that.",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := a.client(cmd.Context())
			if err != nil {
				return err
			}
			grants, err := client.Grants(cmd.Context())
			if err != nil {
				return err
			}
			ending := slices.DeleteFunc(grants, func(grant api.Grant) bool { return grant.ID != args[0] && grant.Role != args[0] })
			if len(ending) == 0 {
				return fmt.Errorf("you have no grant or request of %q; `telltale access status` shows those you have", args[0])
			}
			// One that fails must not keep the others.
			var failed []error
			for _, grant := range ending {
				if err := client.Revoke(cmd.Context(), grant.ID); err != nil {
					failed = append(failed, fmt.Errorf("%s (%s) goes on: %w", grant.Role, grant.ID, err))
					continue
				}
				if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Ended %s (%s)\n", grant.Role, grant.ID); err != nil {
					failed = append(failed, err)
				}
			}
			return errors.Join(failed...)
		},
	}
}
