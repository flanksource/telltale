package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/flanksource/clicky/task"
	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/internal/lifetime"
	"github.com/flanksource/telltale/internal/otelreceiver"
	"github.com/flanksource/telltale/internal/rules"
	"github.com/flanksource/telltale/internal/selfagent"
	"github.com/flanksource/telltale/internal/setup"
	"github.com/flanksource/telltale/pkg/datadir"
	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/proxy/localname"
	"github.com/flanksource/telltale/pkg/traces"
	"github.com/flanksource/telltale/pkg/tracing/prometheus"
	"github.com/flanksource/telltale/webapp"
	"github.com/spf13/cobra"
)

type Options struct {
	Root    *cobra.Command
	Version string
	Host    string
	Port    int
	// AllowedHosts are names that a server on a loopback address answers to beside its own.
	AllowedHosts []string
	Dev          bool
	UIPort       int
	WebDirectory string
	// DataDir is the cache root holding the run stores, the OTLP receiver's
	// store and the rule event journal.
	DataDir string
	// ConfigDirs hold the agent tokens and groups catalog, first one winning.
	ConfigDirs   []datadir.ConfigDir
	RulesFile    string
	EnforceRules bool
	OTLP         otelreceiver.Options
	SelfTrace    bool
	Prometheus   bool
	// SessionStore is the configured connection:// reference for session state.
	SessionStore string
	// Setup lets whoever has the code that is printed plan a broker or a ledger. This
	// process never makes them: SetupAddress is of the one that can, on this machine.
	Setup        bool
	SetupAddress string
	// SetupRelease is the fullname of the chart.
	SetupRelease  string
	sessionStores traces.SessionStores
}

func Run(ctx context.Context, options Options) (err error) {
	if options.Root == nil {
		return fmt.Errorf("command root is required")
	}
	if options.DataDir == "" || len(options.ConfigDirs) == 0 {
		return fmt.Errorf("serve: a data dir and config dirs are required (got %q, %v)", options.DataDir, options.ConfigDirs)
	}
	if options.Port < 0 || options.Port > 65535 || options.UIPort < 0 || options.UIPort > 65535 {
		return fmt.Errorf("port must be 0..65535 and ui-port must be 0..65535")
	}
	for _, name := range options.AllowedHosts {
		if err := localname.Validate(name); err != nil {
			return fmt.Errorf("--allowed-host: %w", err)
		}
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if options.EnforceRules && options.RulesFile == "" {
		return fmt.Errorf("--enforce-rules requires --rules")
	}
	connections, err := telltale.OpenConnections()
	if err != nil {
		return err
	}
	sessionStores, closeSessions, err := traces.OpenSessionStores(ctx, options.DataDir, options.SessionStore, connections)
	if err != nil {
		return err
	}
	defer closeSessions()
	options.sessionStores = sessionStores
	var monitor *rules.Service
	if options.RulesFile != "" {
		monitor, err = rules.Open(options.DataDir, options.RulesFile, options.EnforceRules)
		if err != nil {
			return err
		}
		monitor.Start(ctx)
		defer func() { err = errors.Join(err, monitor.Close()) }()
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(options.Host, strconv.Itoa(options.Port)))
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer func() {
		if closeErr := listener.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			err = errors.Join(err, closeErr)
		}
	}()
	apiURL := "http://" + listener.Addr().String()
	telemetry, err := openTelemetry(ctx, options)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, telemetry.close()) }()
	var metrics prometheus.Server
	if options.Prometheus {
		managed := prometheus.NewManaged(options.DataDir)
		defer func() { err = errors.Join(err, managed.Release(ctx)) }()
		metrics, err = managed.Server(ctx)
		if err != nil {
			return fmt.Errorf("serve --prometheus: %w", err)
		}
	}
	definitions, err := definition.NewService(definition.NewStore(options.ConfigDirs), connections)
	if err != nil {
		return err
	}
	traceMount, err := telltale.NewHandler(telltale.HandlerOptions{DataDir: options.DataDir, Prefix: TracesMount, Connections: connections, Definitions: definitions, SessionStores: sessionStores})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, traceMount.Close()) }()
	top := NewTopHandler()
	requireAPIAuth := !listener.Addr().(*net.TCPAddr).IP.IsLoopback()
	defer func() { err = errors.Join(err, top.Close()) }()
	handlerOptions := HandlerOptions{Root: options.Root, Version: options.Version, DataDir: options.DataDir, ConfigDirs: options.ConfigDirs, RequireAPIAuth: requireAPIAuth, Traces: traceMount, Top: top, Rules: monitor, Connections: connections, OTLP: telemetry.httpHandler(requireAPIAuth), SelfTrace: telemetry.tracer, Record: selfagent.Handler}
	setupCode, err := openSetup(ctx, options, &handlerOptions)
	if err != nil {
		return err
	}
	var handler http.Handler
	if options.Dev {
		var vite *viteServer
		vite, err = startVite(ctx, devOptions{Options: options, apiURL: apiURL, cancel: cancel})
		if err == nil {
			defer func() { err = errors.Join(err, vite.stop()) }()
			handler, err = routes(handlerOptions, vite.proxy())
		}
	} else {
		handler, err = servingHandler(handlerOptions)
	}
	if err != nil {
		return err
	}
	stopAgent, err := selfagent.Start(true, options.Version)
	if err != nil {
		return err
	}
	if stopAgent != nil {
		defer stopAgent()
	}
	if !requireAPIAuth {
		handler = localname.Guard{Next: handler, Allowed: options.AllowedHosts, Hint: "; start it with --allowed-host to add a name that you trust"}
	}
	telemetry.start(cancel)
	dataDir, err := filepath.Abs(options.DataDir)
	if err != nil {
		return fmt.Errorf("resolve data dir %q: %w", options.DataDir, err)
	}
	dirs := storageDirs{Runs: filepath.Join(dataDir, traces.Dir), Config: options.ConfigDirs, Connections: connections.Layers()}
	if telemetry.store != nil {
		dirs.Spans = otelreceiver.StorePath(dataDir)
	}
	if monitor != nil {
		dirs.RuleEvents = rules.JournalPath(dataDir)
	}
	if _, err := fmt.Fprint(options.Root.OutOrStdout(), dirs); err != nil {
		return fmt.Errorf("write storage directories: %w", err)
	}
	if telemetry.listener != nil {
		endpoints := otlpEndpoints{
			GRPC:     telemetry.listener.Addr(),
			API:      listener.Addr(),
			GRPCAuth: !telemetry.listener.Addr().(*net.TCPAddr).IP.IsLoopback(),
			HTTPAuth: requireAPIAuth,
		}
		if endpoints.GRPCAuth || requireAPIAuth {
			if endpoints.Host, err = os.Hostname(); err != nil {
				return fmt.Errorf("name this host for the OTLP endpoints: %w", err)
			}
		}
		if _, err := fmt.Fprint(options.Root.OutOrStdout(), endpoints); err != nil {
			return fmt.Errorf("write OTLP endpoints: %w", err)
		}
	}
	if _, err := fmt.Fprintf(options.Root.OutOrStdout(), "Telltale API: %s\n", apiURL); err != nil {
		return fmt.Errorf("write server URL: %w", err)
	}
	if setupCode != "" {
		// Only here: the log of requests and the traces never have it.
		if err := PrintSetupCode(options.Root, setupCode); err != nil {
			return err
		}
	}
	if options.Prometheus {
		if _, err := fmt.Fprintf(options.Root.OutOrStdout(), "VictoriaMetrics: %s\n", metrics.URL); err != nil {
			return fmt.Errorf("write VictoriaMetrics URL: %w", err)
		}
	}
	err = serve(ctx, httpOptions{listener: listener, handler: handler})
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		err = errors.Join(err, cause)
	}
	return err
}

// PrintSetupCode shows a code to whoever can read what the process prints.
func PrintSetupCode(root *cobra.Command, code string) error {
	if _, err := fmt.Fprintf(root.ErrOrStderr(), "Setup code: %s\nIt works once, for an hour. Enter it on the page /setup of the web workspace.\n", code); err != nil {
		return fmt.Errorf("write the setup code: %w", err)
	}
	return nil
}

// openSetup adds setup to a server that was asked for it, and gives its code.
func openSetup(ctx context.Context, options Options, handler *HandlerOptions) (code string, err error) {
	if options.SetupAddress != "" {
		handler.Setup, err = ForwardSetup(options.SetupAddress)
		return "", err
	}
	if !options.Setup {
		return "", nil
	}
	service, code, err := setup.New(ctx, setup.Options{Release: options.SetupRelease, Print: func(code string) error { return PrintSetupCode(options.Root, code) }})
	if err != nil {
		return "", fmt.Errorf("serve --setup: %w", err)
	}
	handler.Setup = SetupHandler(service)
	return code, nil
}

func servingHandler(options HandlerOptions) (http.Handler, error) {
	assets, err := webapp.Assets()
	if err != nil {
		return nil, err
	}
	options.Assets = assets
	return NewHandler(options)
}

type httpOptions struct {
	listener net.Listener
	handler  http.Handler
}

func serve(ctx context.Context, options httpOptions) error {
	task.SetNoRender(true)
	httpServer := &http.Server{Handler: options.handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: time.Minute,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	run := lifetime.Start("HTTP server", func() error {
		err := httpServer.Serve(options.listener)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	})
	select {
	case <-ctx.Done():
	case <-run.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	shutdownErr := httpServer.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		shutdownErr = errors.Join(shutdownErr, httpServer.Close())
	}
	return errors.Join(shutdownErr, run.Wait())
}
