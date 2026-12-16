package opensearchactivity

import (
	"context"
	"errors"
	"fmt"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/query/searchactivity"
)

type Publish func(context.Context, Row) error

func ValidateProfile(profile query.Profile) error {
	if profile.Provider.Type != "opensearch" && profile.Provider.Type != "opentelemetry" {
		return fmt.Errorf("OpenSearch activity requires an opensearch or opentelemetry profile, got %q", profile.Provider.Type)
	}
	if profile.Kind() == query.KindTrace {
		return fmt.Errorf("OpenSearch activity requires a bounded query profile, got trace profile %q", profile.Name)
	}
	return nil
}

// Execute samples one profile read and emits its completion after the provider
// has joined its sampler. The query and sampler can finish independently.
func Execute(ctx dbcontext.Context, profile query.Profile, params map[string]any, publish Publish) (*query.Result, error) {
	activity := observation{ctx: ctx, publish: publish}
	diagnostics := query.NewDiagnostics(query.DiagnosticOptions{
		Provider: profile.Provider.Type, Walk: true, AutoDiagnose: -1,
		OnSession: activity.started, OnSample: activity.sample, OnSampleError: activity.sampleError,
		OnSearchComplete: activity.completed,
	})
	result, err := query.Execute(query.WithDiagnosticSink(ctx, diagnostics), profile, params)
	flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return result, errors.Join(err, activity.finish(flush, err))
}

type observation struct {
	ctx        context.Context
	publish    Publish
	id         string
	completion *searchactivity.Completion
	writeErr   error
	monitorErr error
}

func (o *observation) started(session query.ServerSession) {
	if session.Engine == searchactivity.EngineOpenSearch && o.id == "" {
		o.id = session.QueryID
		o.emit(o.ctx, o.event("starting"))
	}
}

func (o *observation) sample(raw query.ServerSample) {
	if sample, ok := raw.(searchactivity.Sample); ok && sample.QueryID == o.id {
		o.emit(o.ctx, FromSample(sample, o.id, true))
	}
}

func (o *observation) sampleError(err error) {
	if o.completion == nil && o.id != "" {
		o.monitorErr = err
		row := o.event("monitoring failed")
		row.Error = err.Error()
		o.emit(o.ctx, row)
	}
}

func (o *observation) completed(completion searchactivity.Completion) {
	if completion.QueryID == o.id {
		o.completion = &completion
	}
}

func (o *observation) event(state string) Row {
	return Row{Identity: o.id, QueryID: o.id, SampledAt: time.Now().UTC(), State: state}
}

func (o *observation) emit(ctx context.Context, row Row) {
	if o.writeErr == nil {
		if err := o.publish(ctx, row); err != nil && !errors.Is(err, o.ctx.Err()) {
			o.writeErr = fmt.Errorf("record OpenSearch activity: %w", err)
		}
	}
}

func (o *observation) finish(ctx context.Context, queryErr error) error {
	row := o.event("completed")
	if row.Identity == "" {
		row.Identity = "query"
	}
	if queryErr != nil {
		row.State, row.Error = "failed", queryErr.Error()
		if errors.Is(queryErr, context.Canceled) || errors.Is(queryErr, context.DeadlineExceeded) {
			row.State = "cancelled"
		}
	}
	if o.completion != nil {
		row.setProgress(o.completion.Progress)
	}
	if o.monitorErr != nil && row.Error == "" {
		row.Error = o.monitorErr.Error()
	}
	o.emit(ctx, row)
	return o.writeErr
}
