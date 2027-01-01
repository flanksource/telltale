// Command gmail-codes tries a policy for one-time codes against a real Gmail inbox, with
// the hub's login and the access gateway in one process.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := newCommand().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newCommand() *cobra.Command {
	var directory, file, policy, sender string
	root := &cobra.Command{Use: "gmail-codes", Short: "Try a policy for one-time codes with a Gmail test inbox", SilenceUsage: true, SilenceErrors: true}
	root.PersistentFlags().StringVar(&directory, "dir", "", "Where the local test hub keeps the login (default gmail-codes in your telltale settings)")
	open := func(ctx context.Context) (*hub, error) {
		if directory == "" {
			settings, err := os.UserConfigDir()
			if err != nil {
				return nil, err
			}
			directory = filepath.Join(settings, "telltale", "gmail-codes")
		}
		return openHub(ctx, directory)
	}

	in := &cobra.Command{Use: "sign-in", Short: "Sign in to the test inbox, and keep the login in the local test hub", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) (err error) {
		a, err := readApp(file)
		if err != nil {
			return err
		}
		h, err := open(cmd.Context())
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, h.Close()) }()
		login, err := a.signIn(cmd.Context(), func(page string) {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Open this where you are signed in as the test inbox:\n\n%s\n\n", page)
		})
		if err != nil {
			return err
		}
		if err := h.keep(cmd.Context(), login); err != nil {
			return err
		}
		token, err := h.issue(cmd.Context())
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Signed in. The hub keeps the login in %s, and has an access token until %s.\n", directory, token.ExpiresAt.Local().Format(time.TimeOnly))
		return err
	}}
	in.Flags().StringVar(&file, "client", "", "The JSON file of a Google client of the type Desktop app")
	_ = in.MarkFlagRequired("client")

	try := &cobra.Command{Use: "try", Short: "Show what an agent gets of the inbox through the policy", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) (err error) {
		policies, err := readPolicy(policy, sender)
		if err != nil {
			return err
		}
		h, err := open(cmd.Context())
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, h.Close()) }()
		c, err := connect(cmd.Context(), h, policies, cmd.ErrOrStderr())
		if err != nil {
			return err
		}
		got, err := c.try(cmd.Context())
		if err != nil {
			if c.answer != "" {
				err = fmt.Errorf("%w\nThe form of Gmail's last answer, without its contents: %s", err, c.answer)
			}
			return err
		}
		return got.show(cmd.OutOrStdout(), c.answer)
	}}
	try.Flags().StringVar(&policy, "policy", "examples/access-proxy/gmail-codes.yaml", "The policy to try")
	try.Flags().StringVar(&sender, "sender", "", "The address whose codes to give, in place of "+exampleSender)
	_ = try.MarkFlagRequired("sender")
	root.AddCommand(in, try)
	return root
}

func (t *tried) show(w io.Writer, answer string) error {
	_, err := fmt.Fprintf(w, "Tools:        %s\nCodes:        %s\nsend_message: %s\n", strings.Join(t.Tools, ", "), t.Codes, t.Refused)
	if err == nil && t.Codes == "[]" {
		_, err = fmt.Fprintf(w, "\nNo code came from that sender in the last 15 minutes.\nThe form of Gmail's answer, without its contents: %s\n", answer)
	}
	return err
}
