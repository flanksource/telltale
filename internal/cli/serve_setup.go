package cli

import (
	"github.com/spf13/cobra"

	"github.com/flanksource/telltale/internal/server"
)

func newServeSetupCommand(root *cobra.Command) *cobra.Command {
	options := server.SetupOptions{Print: func(code string) error { return server.PrintSetupCode(root, code) }}
	cmd := &cobra.Command{
		Use: "setup", Short: "Make an access broker or a vault's ledger for the web page of a server beside it", Args: cobra.NoArgs,
		Long: "The Helm chart runs this in a container of its own, which alone has rights in the cluster. telltale serve --setup-address passes on what the web page sends.",
		RunE: func(cmd *cobra.Command, _ []string) error { return server.RunSetup(cmd.Context(), options) },
	}
	cmd.Flags().StringVar(&options.Listen, "listen", "127.0.0.1:8082", "Address of this machine to listen on")
	cmd.Flags().StringVar(&options.Release, "release", "telltale", "Name that the chart's objects begin with")
	return cmd
}
