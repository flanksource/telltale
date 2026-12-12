package pgproxy

import (
	"fmt"
	"iter"

	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/commons-db/connection/sqlobserve"
	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/telltale/pkg/agentclient"
	"github.com/flanksource/telltale/pkg/tracing"
	tracesql "github.com/flanksource/telltale/pkg/tracing/sql"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

type UnifiedParams struct {
	Params
	tracesql.StatementFilters `seams:"self,agent"`
	Connections               []string `json:"connections,omitempty" clicky:"title=Connection name filter,desc=Enter connection names used by the observed application to limit SQL capture. Leave blank for all connections on a Go agent or for Telltale's own database when tracing Telltale. Use * to capture all JVM connections." seams:"self,agent"`
	MinDuration               string   `json:"minDuration,omitempty" clicky:"title=Minimum duration,format=duration,desc=Record statements that ran at least this long" seams:"self,agent"`
}

func (p UnifiedParams) sqlParams() tracesql.Params {
	connections := p.Connections
	if len(connections) == 0 {
		connections = defaultConnections(p.Target.Seam)
	}
	return tracesql.Params{
		Options: tracesql.Options{Connections: connections, MinDuration: p.MinDuration, StatementFilters: p.StatementFilters},
		Target:  p.Target,
	}
}

// defaultConnections are what a capture naming no connections observes: in
// an attached process, whose connection names whoever attaches cannot know,
// every connection and its own database; in telltale, telltale's database.
func defaultConnections(seam target.Seam) []string {
	if seam == target.Agent {
		return []string{sqlobserve.EveryConnection, sqlobserve.OwnDatabase}
	}
	return []string{sqlobserve.OwnDatabase}
}
func (p UnifiedParams) Validate() error {
	if p.Target.Seam == target.Proxy {
		if len(p.Tables) > 0 || len(p.Types) > 0 {
			return fmt.Errorf("tables and types apply to the %s and %s seams", target.Self, target.Agent)
		}
		return p.Options.Validate()
	}
	if p.Listen != "" || len(p.Export) > 0 {
		return fmt.Errorf("listen and export configure the proxy: they apply only to the %s seam, not %s", target.Proxy, p.Target.Seam)
	}
	return p.sqlParams().Validate()
}

type unified struct {
	self interface {
		tracing.TraceHandler[tracesql.Params, tracesql.StatementRow]
		tracing.Preparer[tracesql.Params, tracesql.StatementRow]
		AgentAvailable(string, target.Target) (bool, error)
	}
}

func (u unified) AgentAvailable(probe string, t target.Target) (bool, error) {
	return u.self.AgentAvailable(probe, t)
}
func (unified) Params() UnifiedParams { return DefaultParams() }

func (unified) DescribeSchema(schema *rpc.OpenAPISchema) {
	delete(schema.Properties["connection"].Extensions, "x-clicky-lookup")
}

// ProxyKind is the `sql` kind armed on its Postgres proxy seam (ProxyPreset).
const ProxyKind = "pg_proxy"

// DefaultParams are the `sql` kind's defaults: the proxy's connection name
// and statement cap on its proxy seam, and no connections, which its self and
// agent seams resolve to their defaultConnections once the target is known. A
// host adjusts a copy of them for Handler.WithDefaults.
func DefaultParams() UnifiedParams {
	return UnifiedParams{Params: pgProxy{}.Params()}
}

// ProxyPreset arms the `sql` kind only on its Postgres proxy seam, as
// ProxyKind.
func ProxyPreset() tracing.PresetOptions[UnifiedParams] {
	return tracing.PresetOptions[UnifiedParams]{Title: "Postgres proxy", Seam: target.Proxy}
}
func (unified) Schema() recordresults.ResultType[tracesql.StatementRow] { return tracesql.ResultType() }
func (u unified) Prepare(ctx dbcontext.Context, p UnifiedParams, out tracing.Emitter[tracesql.StatementRow]) (dbcontext.Context, func() error, error) {
	if p.Target.Seam == target.Proxy {
		return (pgProxy{}).Prepare(ctx, p.Params, out)
	}
	return u.self.Prepare(ctx, p.sqlParams(), out)
}
func (u unified) Handle(ctx dbcontext.Context, p UnifiedParams, out tracing.Emitter[tracesql.StatementRow], rows tracing.Records[tracesql.StatementRow]) error {
	if p.Target.Seam == target.Proxy {
		return (pgProxy{}).Handle(ctx, p.Params, out, rows)
	}
	return u.self.Handle(ctx, p.sqlParams(), out, rows)
}
func (unified) Summarize(rows iter.Seq[tracesql.StatementRow]) (map[string]any, error) {
	return tracesql.WindowVars(rows), nil
}

func UnifiedKind(registry *agentclient.Registry) *tracing.Handler[UnifiedParams, tracesql.StatementRow] {
	return tracing.NewHandler[UnifiedParams, tracesql.StatementRow](unified{self: tracesql.NewCapture(registry)}, tracing.Capabilities{Live: true}, target.Self, target.Agent, target.Proxy).
		WithSecretMasking().WithTruncation(maxValueBytes)
}
