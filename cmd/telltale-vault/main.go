// Command telltale-vault runs the services of a vault network. It is kept apart
// from the telltale CLI because all of its code is measured and trusted.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault/service"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newCommand().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newCommand() *cobra.Command {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	root := &cobra.Command{Use: "telltale-vault", Short: "Run a vault, an observer or a ledger", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(
		command("serve", "Run a cloud vault, which holds shares and does operations", func(ctx context.Context, s *service.Vault) error { return s.Run(ctx, log) }),
		command("observe", "Check the vaults that the policies name, again and again", func(ctx context.Context, s *service.Observer) error { return s.Run(ctx, log) }),
		command("ledger", "Keep an organization's ledger", func(ctx context.Context, s *service.Ledger) error { return s.Run(ctx, log) }),
	)
	var member *cobra.Command
	member = command("member", "Describe a vault that is a pod, for administrators to enrol", func(ctx context.Context, s *service.Vault) error {
		described, err := s.Describe(ctx)
		if err != nil {
			return err
		}
		text, err := yaml.Marshal(described)
		if err != nil {
			return err
		}
		_, err = member.OutOrStdout().Write(text)
		return err
	})
	root.AddCommand(member)
	return root
}

func command[T any](name, short string, run func(context.Context, *T) error) *cobra.Command {
	return &cobra.Command{Use: name + " <settings.yaml>", Short: short, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		settings, err := service.Load[T](args[0])
		if err != nil {
			return err
		}
		return run(cmd.Context(), settings)
	}}
}
