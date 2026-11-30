package opensearchtop

import (
	"context"
	"fmt"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/query/profilestore"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/commons-db/recordstore/sampleframe"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/opensearchactivity"
	tracequery "github.com/flanksource/telltale/pkg/tracing/query"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

type RunSource interface {
	Follow(context.Context, opensearchactivity.Publish) error
	Close() error
}

type Dependencies struct {
	Profiles      tracequery.ProfileResolver
	BeforeExecute profilestore.BeforeExecuteFunc
	OpenRun       func(ctx context.Context, runID, stream string) (RunSource, error)
}

type handler struct{ deps Dependencies }
type captureKey struct{}
type capture func(dbcontext.Context, tracing.Emitter[opensearchactivity.Row]) error

func (handler) Params() Params { return Params{} }

func (handler) Schema() recordresults.ResultType[opensearchactivity.Row] {
	return opensearchactivity.Schema()
}

func New(deps Dependencies) *tracing.Handler[Params, opensearchactivity.Row] {
	return tracing.NewHandler[Params, opensearchactivity.Row](handler{deps}, tracing.Capabilities{Follow: true}, target.Host).
		WithTop(tracing.TopSpec{Identity: []string{"identity"}, Order: query.Order{{Column: "elapsedMs", Desc: true}, {Column: "identity"}}})
}

func (h handler) Prepare(ctx dbcontext.Context, params Params, out tracing.Emitter[opensearchactivity.Row]) (dbcontext.Context, func() error, error) {
	if params.Profile != "" {
		run, err := h.prepareProfile(ctx, params.Options)
		out.Describe("OpenSearch activity for profile " + params.Profile)
		return ctx.WithValue(captureKey{}, run), nil, err
	}
	if params.RunID != "" {
		if h.deps.OpenRun == nil {
			return ctx, nil, fmt.Errorf("OpenSearch activity requires access to the source run store")
		}
		source, err := h.deps.OpenRun(ctx, params.RunID, params.Stream)
		if err != nil {
			return ctx, nil, err
		}
		name := "run " + params.RunID
		out.Describe("OpenSearch activity for " + name)
		run := capture(func(ctx dbcontext.Context, out tracing.Emitter[opensearchactivity.Row]) error {
			return source.Follow(ctx, publishRows(out, name))
		})
		return ctx.WithValue(captureKey{}, run), source.Close, nil
	}
	run, err := prepareConnection(ctx, params.Options, out)
	return ctx.WithValue(captureKey{}, run), nil, err
}

func (handler) Handle(ctx dbcontext.Context, _ Params, out tracing.Emitter[opensearchactivity.Row], _ tracing.Records[opensearchactivity.Row]) error {
	run, ok := ctx.Value(captureKey{}).(capture)
	if !ok || run == nil {
		return fmt.Errorf("OpenSearch top capture was not prepared")
	}
	return run(ctx, out)
}

func (h handler) prepareProfile(ctx dbcontext.Context, options Options) (capture, error) {
	if h.deps.Profiles == nil || h.deps.BeforeExecute == nil {
		return nil, fmt.Errorf("OpenSearch activity requires access to saved query profiles")
	}
	profile, err := h.deps.Profiles.Resolve(ctx, options.Profile)
	if err != nil {
		return nil, fmt.Errorf("resolve profile %q: %w", options.Profile, err)
	}
	if err := opensearchactivity.ValidateProfile(profile); err != nil {
		return nil, err
	}
	return func(ctx dbcontext.Context, out tracing.Emitter[opensearchactivity.Row]) error {
		release, err := h.deps.BeforeExecute(ctx, []profilestore.ReadRequest{{Profile: profile, Params: options.Params}})
		if err != nil {
			return fmt.Errorf("prepare profile %q: %w", options.Profile, err)
		}
		defer release()
		_, err = opensearchactivity.Execute(ctx, profile, options.Params, publishRows(out, "profile "+options.Profile))
		return err
	}, nil
}

func publishRows(out tracing.Emitter[opensearchactivity.Row], source string) opensearchactivity.Publish {
	return func(ctx context.Context, row opensearchactivity.Row) error {
		frame := activityFrame(source, row.SampledAt, row.SampledAt, row.Metrics)
		frame.Observed = 1
		frame.Summary["state"] = row.State
		return tracing.PublishFrame(ctx, out, frame, []opensearchactivity.Row{row})
	}
}

func activityFrame(source string, started, completed time.Time, metrics opensearchactivity.Metrics) sampleframe.Frame {
	return sampleframe.Frame{Source: source, StartedAt: started, CompletedAt: completed,
		Summary: map[string]any{"clusterMetrics": metrics}}
}
