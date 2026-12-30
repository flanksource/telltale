package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/flanksource/clicky"
	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/telltale/internal/otelreceiver"
	"github.com/flanksource/telltale/internal/recording"
	"github.com/flanksource/telltale/internal/server"
	"github.com/flanksource/telltale/internal/storage"
	"github.com/flanksource/telltale/pkg/datadir"
	"github.com/flanksource/telltale/pkg/definition"
	"github.com/spf13/cobra"
)

func NewRoot(version string) *cobra.Command {
	root := &cobra.Command{
		Use: "telltale", Short: "Telltale", Version: version, SilenceUsage: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			clicky.Flags.UseFlags()
			cmd.SetContext(storage.WithQuery(cmd.Context()))
			if err := resolveDataDir(cmd); err != nil {
				return err
			}
			return EnableHTTPWireLogging()
		},
	}
	clicky.BindAllFlags(root.PersistentFlags(), "format")
	root.PersistentFlags().String(sessionStoreFlag, "", "Redis or Valkey connection:// reference for trace session state")
	options := server.Options{Root: root, Version: version, Host: "localhost", Port: 8080, WebDirectory: "webapp", OTLP: otelreceiver.DefaultOptions()}
	recorder := recording.Options{Version: version}
	var untilEOF bool
	serve := &cobra.Command{
		Use: "serve", Short: "Start the HTTP API and web UI", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if recorder.Socket != "" {
				recorder.DataDir = options.DataDir
				return recording.Serve(cmd.Context(), recorder)
			}
			if cmd.Flags().Changed("setup-release") && !options.Setup {
				return errors.New("--setup-release is only for --setup")
			}
			if options.Setup && options.SetupAddress != "" {
				return errors.New("--setup and --setup-address exclude each other: setup runs in this process, or in another")
			}
			var err error
			if options.ConfigDirs, err = datadir.ConfigDirs(); err != nil {
				return err
			}
			if options.SessionStore, err = sessionStoreReference(cmd); err != nil {
				return err
			}
			ctx := cmd.Context()
			if untilEOF {
				ended, end := context.WithCancel(ctx)
				defer end()
				go func() {
					_, _ = io.Copy(io.Discard, cmd.InOrStdin())
					end()
				}()
				ctx = ended
			}
			return server.Run(ctx, options)
		},
	}
	serve.Flags().StringVar(&recorder.Socket, "socket", "", "Serve only the recording API on a private Unix socket")
	recorder.BindLimits(serve.Flags())
	serve.Flags().StringVar(&options.Host, "host", options.Host, "API bind address")
	serve.Flags().BoolVar(&untilEOF, "until-stdin-ends", false, "Stop once stdin ends. A program that starts this server and holds its stdin takes it along, however that program ends")
	serve.Flags().StringSliceVar(&options.AllowedHosts, "allowed-host", nil, "Name that a server on localhost also answers to, such as host.docker.internal. It refuses others, since any site can point its name at your computer")
	serve.Flags().IntVar(&options.Port, "port", options.Port, "API port (0 selects a free port)")
	serve.Flags().BoolVar(&options.Dev, "dev", false, "Start Vite with local Clicky UI source and HMR")
	serve.Flags().IntVar(&options.UIPort, "ui-port", options.UIPort, "Vite port in development (0 selects a free port)")
	serve.Flags().StringVar(&options.WebDirectory, "web-dir", options.WebDirectory, "Frontend source directory for --dev")
	bindDataDir(serve.Flags(), &options.DataDir)
	serve.Flags().StringVar(&options.RulesFile, "rules", "", "Continuously observe resource rules from this YAML file")
	serve.Flags().BoolVar(&options.EnforceRules, "enforce-rules", false, "Execute resource rule hooks (default: observation only)")
	serve.Flags().BoolVar(&options.OTLP.Enabled, "otlp", false, "Continuously receive OTLP traces and Profiles into local storage")
	serve.Flags().BoolVar(&options.Prometheus, "prometheus", false, "Keep VictoriaMetrics available for Prometheus scrape captures in this data directory")
	serve.Flags().BoolVar(&options.SelfTrace, "self-trace", false, "Trace HTTP requests to the local OTLP receiver (enables --otlp)")
	serve.Flags().BoolVar(&options.Setup, "setup", false, "Set up an access broker or a vault's ledger from the web page, with a code that is printed once. It shows the objects for you to apply")
	serve.Flags().StringVar(&options.SetupAddress, "setup-address", "", "Address on this machine of telltale serve setup, which can make them, such as http://127.0.0.1:8082")
	serve.Flags().StringVar(&options.SetupRelease, "setup-release", "telltale", "Name that the chart's objects begin with, for --setup")
	serve.Flags().StringVar(&options.OTLP.GRPCListen, "otlp-grpc-listen", options.OTLP.GRPCListen, "OTLP gRPC listen address")
	serve.Flags().DurationVar(&options.OTLP.Retention, "otlp-retention", options.OTLP.Retention, "Received telemetry retention from ingestion time")
	serve.Flags().IntVar(&options.OTLP.MaxRequestBytes, "otlp-max-request-bytes", options.OTLP.MaxRequestBytes, "Maximum OTLP request bytes before and after decompression")
	serve.Flags().IntVar(&options.OTLP.MaxSpans, "otlp-max-spans", options.OTLP.MaxSpans, "Maximum spans or Profile samples per OTLP request")
	serve.Flags().IntVar(&options.OTLP.MaxInflight, "otlp-max-inflight", options.OTLP.MaxInflight, "Maximum concurrent OTLP exports across both transports")
	serve.AddCommand(newServeSetupCommand(root))
	root.AddCommand(serve, newTraceCommand(), newConnectionCommand(), newRunCommand(), newTopCommand(), newProfileCommand(), newRulesCommand(), newAgentsCommand())
	root.AddCommand(newRecordsCommand(), newDefinitionsCommand(), newPoliciesCommand(), newAccessCommand(defaultAccessSignIn()), newVaultCommand(), newExplainCommand(), newJVMCommand(), newStorageCommand())
	// Kind presets first, so an operation declared below one, such as
	// `jvm trace probes`, becomes a subcommand of the runnable preset.
	addKindCommands(root)
	addJVMOperations(root)
	builtins, err := definition.Builtins()
	if err != nil {
		panic(err)
	}
	for _, def := range builtins {
		if existing, _, err := root.Find([]string{def.Name}); err == nil && existing != root {
			panic(fmt.Sprintf("built-in trace definition %q is named as the %q command", def.Name, existing.CommandPath()))
		}
		root.AddCommand(newPresetCommand(def))
	}
	rpc.InstallInteractive(root)
	withHelp(root)
	return root
}
