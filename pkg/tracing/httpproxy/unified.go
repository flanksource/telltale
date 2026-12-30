package httpproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"time"

	"github.com/flanksource/clicky/rpc"
	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/telltale/pkg/agentclient"
	"github.com/flanksource/telltale/pkg/httpx"
	"github.com/flanksource/telltale/pkg/tracing"
	tracehttp "github.com/flanksource/telltale/pkg/tracing/http"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

type UnifiedParams struct {
	Params
	Direction     tracehttp.Direction `json:"direction,omitempty" clicky:"title=Direction,desc=Incoming requests outgoing clients or both" seams:"self,agent,overlay"`
	Features      []string            `json:"features,omitempty" clicky:"title=Features,desc=HTTP features to observe" seams:"self,agent,overlay"`
	dedupDuration time.Duration
}

var (
	ErrProxyFeatures      = errors.New("features cannot be used with the proxy seam")
	ErrInvalidDedupWindow = errors.New("invalid dedupWindow")
)

func (p UnifiedParams) httpParams() tracehttp.Params {
	return tracehttp.Params{Options: tracehttp.Options{Selection: tracehttp.Selection{Direction: p.Direction, Hosts: p.Hosts, Paths: p.Paths}, Bodies: p.Bodies, Redact: p.Redact, Features: p.Features, DedupWindow: p.DedupWindow}, Target: p.Target}
}

func (p *UnifiedParams) ValidateInput(raw json.RawMessage) error {
	if (p.Target.Seam != target.Proxy && p.Target.Seam != target.Overlay) || len(raw) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if _, ok := fields["features"]; p.Target.Seam == target.Overlay {
		if !ok {
			p.Features = []string{"http"}
		}
	} else if ok {
		return ErrProxyFeatures
	}
	return nil
}

func (p *UnifiedParams) Validate() error {
	p.dedupDuration = 0
	if p.DedupWindow != "" {
		value, err := time.ParseDuration(p.DedupWindow)
		if err != nil || value < 0 {
			return fmt.Errorf("%w %q: expected a non-negative duration such as 1h", ErrInvalidDedupWindow, p.DedupWindow)
		}
		p.dedupDuration = value
	}
	if p.Target.Seam == target.Proxy {
		if p.Direction != "" {
			return errors.New("direction applies to HTTP on an agent or in telltale")
		}
		return errors.Join(p.Options.Validate(), p.validatePolicies())
	}
	if p.configured() || len(p.Policies) > 0 {
		return fmt.Errorf("listen, export, ca, transform and policies configure the proxy: they apply only to the %s seam, not %s", target.Proxy, p.Target.Seam)
	}
	return p.httpParams().Validate()
}

type unified struct {
	self interface {
		tracing.TraceHandler[tracehttp.Params, tracehttp.Exchange]
		tracing.Preparer[tracehttp.Params, tracehttp.Exchange]
		AgentAvailable(string, target.Target) (bool, error)
	}
}

func (u unified) AgentAvailable(probe string, t target.Target) (bool, error) {
	return u.self.AgentAvailable(probe, t)
}
func (unified) Params() UnifiedParams { return DefaultParams() }

func (unified) DescribeSchema(schema *rpc.OpenAPISchema) {
	inactive := func(field *rpc.OpenAPISchema) *rpc.OpenAPISchema {
		copy := *field
		copy.Extensions = map[string]any{"const": "", "x-hidden": true}
		return &copy
	}
	exports := *schema.Properties["export"]
	exports.Properties = maps.Clone(exports.Properties)
	exports.Properties["ca"] = inactive(exports.Properties["ca"])
	schema.Extensions["allOf"] = []any{map[string]any{
		"if": map[string]any{
			"required": []string{"mode"}, "properties": map[string]any{"mode": map[string]any{"const": ModeMITM}},
		},
		"else": map[string]any{"properties": map[string]any{
			"upstreamCA": inactive(schema.Properties["upstreamCA"]), "export": &exports,
		}},
	}}
}

// ProxyKind is the `http` kind armed on its proxy seam (ProxyPreset).
const ProxyKind = "http_proxy"

// DefaultParams are the `http` kind's defaults: telltale's HTTP feature on
// its self and agent seams, and the proxy's mode and body cap on its proxy
// seam. A host adjusts a copy of them for Handler.WithDefaults.
func DefaultParams() UnifiedParams {
	return UnifiedParams{Params: proxy{}.Params(), Features: []string{httpx.Feature}}
}

// ProxyPreset arms the `http` kind only on its proxy seam, as ProxyKind,
// without the features only its other seams observe.
func ProxyPreset() tracing.PresetOptions[UnifiedParams] {
	return tracing.PresetOptions[UnifiedParams]{Title: "HTTP proxy", Seam: target.Proxy, Defaults: func(p *UnifiedParams) { p.Features = nil }}
}
func (unified) Schema() recordresults.ResultType[tracehttp.Exchange] { return proxy{}.Schema() }
func (u unified) Prepare(ctx dbcontext.Context, p UnifiedParams, out tracing.Emitter[tracehttp.Exchange]) (dbcontext.Context, func() error, error) {
	if p.Target.Seam == target.Proxy {
		return (proxy{}).Prepare(ctx, p.Params, out)
	}
	return u.self.Prepare(ctx, p.httpParams(), out)
}
func (u unified) Handle(ctx dbcontext.Context, p UnifiedParams, out tracing.Emitter[tracehttp.Exchange], rows tracing.Records[tracehttp.Exchange]) error {
	if p.Target.Seam == target.Proxy {
		return (proxy{}).Handle(ctx, p.Params, out, rows)
	}
	return u.self.Handle(ctx, p.httpParams(), out, rows)
}
func (unified) Formats() []tracing.ExportFormat { return []tracing.ExportFormat{tracehttp.HAR} }
func (unified) Export(format string, rows iter.Seq[tracehttp.Exchange], w io.Writer) error {
	return tracehttp.Export(format, rows, w)
}
func (unified) Summarize(rows iter.Seq[tracehttp.Exchange]) (map[string]any, error) {
	return (proxy{}).Summarize(rows)
}

func UnifiedKind(registry *agentclient.Registry) *tracing.Handler[UnifiedParams, tracehttp.Exchange] {
	return tracing.NewHandler[UnifiedParams, tracehttp.Exchange](unified{self: tracehttp.NewCapture(registry)}, tracing.Capabilities{Live: true}, target.Self, target.Agent, target.Proxy, target.Overlay).
		WithDeduplication(tracehttp.Key, func(p UnifiedParams) time.Duration { return p.dedupDuration }).
		WithSecretMasking().WithTruncation(maxValueBytes).WithJSONProcessor(tracehttp.RequestBody, tracehttp.ResponseBody)
}
