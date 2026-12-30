package traces

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/flanksource/telltale/internal/gooverlay"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/goprof"
	"github.com/flanksource/telltale/pkg/tracing/httpproxy"
	"github.com/flanksource/telltale/pkg/tracing/pgproxy"
	"github.com/flanksource/telltale/pkg/tracing/processcapture"
	tracesql "github.com/flanksource/telltale/pkg/tracing/sql"
	"github.com/flanksource/telltale/pkg/tracing/stacks"
	"github.com/flanksource/telltale/pkg/tracing/target"
	"github.com/flanksource/telltale/pkg/tracing/terminal"
)

// The environment variables the `http` and `sql` proxies, and their
// http_proxy and pg_proxy presets, hand a command.
var (
	httpExports = []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", "SSL_CERT_FILE", "CURL_CA_BUNDLE", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "GIT_SSL_CAINFO", "AWS_CA_BUNDLE"}
	sqlExports  = []string{"DATABASE_URL", "GAVEL_DB_DSN", "PGHOST", "PGPORT", "PGSSLMODE"}
)

// The builtin kinds, registered before any command or run reads the catalog.
// The `http` and `sql` kinds default to telltale's own traffic:
// its HTTP feature and its own database; their http_proxy and pg_proxy
// presets arm them only on their proxy seam. goprof reads gops agents, at the
// address their port files give.
func init() {
	for _, registration := range []Registration{
		{
			Name: processcapture.Kind, Title: "Processes", Seams: []target.Seam{target.Process, target.Host}, DefaultSeam: target.Process,
			Summary:     "Record process identities, resource changes and numeric metrics",
			Description: "Follows a process tree or the host. Stores startup metadata, environment and grouping tags once, files and receiving sockets as added/removed events, and numeric metrics in a separate wide table. TCP connections are unique peers per process, with inferred or unknown direction.",
			Examples: []Example{
				{Args: "--environment-prefixes AWS_ -- make deploy", Says: "record the tree with each process's AWS_ variables"},
				{Args: "--pid 1234 --duration 30s", Says: "follow process 1234's tree for 30 seconds"},
			},
			New: func(deps KindDeps) tracing.TracePlugin {
				return processcapture.NewKind(deps.Sampler, processcapture.KindOptions{Dumpers: deps.Dumpers})
			},
		},
		{
			Name: stacks.Kind, Title: "Stacks", Seams: []target.Seam{target.Process, target.Agent, target.Self}, DefaultSeam: target.Process,
			Checkpoint: stacks.CheckpointParams{Reason: "interval"},
			Summary:    "Dump the stacks of a process at each checkpoint",
			Description: "Dumps the goroutines of a Go process, or the threads of any other with the OS sampler, at each checkpoint: " +
				"every --every, and as an attached run stops. A run of a command dumps the command; --pid dumps that process.",
			Examples: []Example{
				{Args: "--every 10s -- ./server", Says: "dump the server's stacks every 10 seconds"},
				{Args: "--pid 1234 --duration 5s", Says: "dump process 1234's stacks once as the run stops"},
			},
			Readable: gopsReadable(func(checkpoint json.RawMessage) (bool, error) {
				var params stacks.CheckpointParams
				err := json.Unmarshal(checkpoint, &params)
				return params.Transport == stacks.TransportGops, err
			}),
			New: func(deps KindDeps) tracing.TracePlugin { return stacks.NewKind(nil, deps.Dumpers) },
		},
		{
			Name: goprof.Kind, Title: "Go profiles", Exports: []string{gooverlay.ProfileEnv}, Seams: []target.Seam{target.Process, target.Agent, target.Self, target.Overlay}, DefaultSeam: target.Process,
			Checkpoint: goprof.CheckpointParams{CheckpointOptions: goprof.CheckpointOptions{Source: goprof.SourceGops, Profile: "heap"}, Reason: "interval"},
			Summary:    "Read the heap profile of a Go process over its gops agent at each checkpoint",
			Description: "Reads a pprof profile of a Go process that runs a gops agent (github.com/google/gops/agent) at each checkpoint: " +
				"every --every, and as an attached run stops. The agent is found from the port file it writes. " +
				"A run of a command profiles the command; --pid profiles that process.",
			Examples: []Example{
				{Args: "--every 30s -- ./server", Says: "read the server's heap every 30 seconds"},
				{Args: "--pid 1234 --duration 1m --every 15s", Says: "read process 1234's heap every 15 seconds for a minute"},
			},
			Readable: gopsReadable(func(checkpoint json.RawMessage) (bool, error) {
				var params goprof.CheckpointParams
				err := json.Unmarshal(checkpoint, &params)
				return params.Source == goprof.SourceGops, err
			}),
			New: func(KindDeps) tracing.TracePlugin { return goprof.NewKind(goprof.Addresses{Gops: stacks.GopsAddress}) },
		},
		{
			Name: "http", Title: "HTTP", Seams: []target.Seam{target.Self, target.Agent, target.Proxy, target.Overlay}, DefaultSeam: target.Self, Armable: true,
			Summary:     "Record HTTP exchanges from an agent or a local proxy",
			Description: "Observes instrumented HTTP in telltale or an agent, or routes a command through a recording proxy.",
			Exports:     append(httpExports, gooverlay.HTTPEnv),
			Examples:    []Example{{Args: "--features http -- true", Says: "record telltale HTTP"}, {Args: "--seam proxy --mode mitm -- curl -sS https://example.com", Says: "record a command through the proxy"}},
			New:         func(KindDeps) tracing.TracePlugin { return httpproxy.UnifiedKind(nil) },
		},
		{
			Name: tracesql.RowKind, Title: "SQL", Seams: []target.Seam{target.Self, target.Agent, target.Proxy, target.Overlay}, DefaultSeam: target.Self, Armable: true,
			Summary:     "Record SQL statements from an agent or a local Postgres proxy",
			Description: "Observes instrumented connections in telltale or an agent, or routes a command through a Postgres proxy.",
			Exports:     append(sqlExports, gooverlay.SQLEnv),
			Examples:    []Example{{Args: "--connections self -- true", Says: "record telltale's database statements"}, {Args: "--pid 4242 --duration 30s", Says: "record every connection of a running process with the telltale SDK"}, {Args: "--seam proxy --dsn postgres://app@localhost:5432/orders -- ./migrate up", Says: "record a command through the Postgres proxy"}},
			New:         func(KindDeps) tracing.TracePlugin { return pgproxy.UnifiedKind(nil) },
		},
		{
			Name: httpproxy.ProxyKind, Base: httpproxy.Kind, Title: "HTTP proxy", Seams: []target.Seam{target.Proxy}, DefaultSeam: target.Proxy, Armable: true,
			Summary:     "Record a command's HTTP exchanges through a local recording proxy",
			Description: "The http kind armed only on its proxy seam: routes a command through a recording proxy and records its exchanges as http does.",
			Exports:     httpExports,
			Examples:    []Example{{Args: "-- curl -sS http://example.com", Says: "record a command through the proxy"}, {Args: "--mode mitm -- curl -sS https://example.com", Says: "decrypt and record a command's HTTPS"}},
			New:         func(KindDeps) tracing.TracePlugin { return httpproxy.UnifiedKind(nil).Preset(httpproxy.ProxyPreset()) },
		},
		{
			Name: pgproxy.ProxyKind, Base: tracesql.RowKind, Title: "Postgres proxy", Seams: []target.Seam{target.Proxy}, DefaultSeam: target.Proxy, Armable: true,
			Summary:     "Record a command's SQL statements through a local Postgres proxy",
			Description: "The sql kind armed only on its proxy seam: routes a command through a Postgres proxy and records its statements as sql does.",
			Exports:     sqlExports,
			Examples:    []Example{{Args: "--dsn postgres://app@localhost:5432/orders -- ./migrate up", Says: "record a command through the Postgres proxy"}},
			New:         func(KindDeps) tracing.TracePlugin { return pgproxy.UnifiedKind(nil).Preset(pgproxy.ProxyPreset()) },
		},
		{
			Name: terminal.Kind, Title: "Terminal", Seams: []target.Seam{target.Self}, DefaultSeam: target.Self,
			Summary: "Record terminal events a host feeds in, not the command's output",
			Description: "Records the terminal events a host such as a test runner feeds the capture. " +
				"A run of a command feeds it none, so it records nothing; the command's output is the run's own output.",
			Examples: []Example{{Args: "-- true", Says: "arm an empty terminal stream"}},
			New:      func(KindDeps) tracing.TracePlugin { return terminal.NewKind() },
		},
	} {
		MustRegister(registration)
	}
}

// gopsReadable refuses a process without a gops agent when its checkpoint
// params, as readsGops tells, read over one: the agent's port file is what a
// gops reading dials, so a process without one could never be read.
func gopsReadable(readsGops func(checkpoint json.RawMessage) (bool, error)) func(int, json.RawMessage) error {
	return func(pid int, checkpoint json.RawMessage) error {
		gops, err := readsGops(checkpoint)
		if err != nil {
			return fmt.Errorf("checkpoint params: %w", err)
		}
		if !gops {
			return nil
		}
		_, err = stacks.GopsPort(pid)
		if errors.Is(err, stacks.ErrNoGopsAgent) {
			return fmt.Errorf("%w; telltale profile %d shows where its time goes without one", err, pid)
		}
		return err
	}
}
