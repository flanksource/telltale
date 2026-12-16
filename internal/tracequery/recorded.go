package tracequery

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons/logger"
	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/internal/otelreceiver"
	"github.com/flanksource/telltale/pkg/traces/read"
	"github.com/flanksource/telltale/pkg/tracing/spans"
)

type spanStore struct {
	run string
	ref read.Ref
	// summary is the store's per-trace summary stream, nil for a store that
	// keeps none: older runs and read-only stores of spans written without it.
	summary *read.Ref
}

// summaryRef is the summary stream of run's store ref. Recorded runs predate
// summaries or are written without them, so a missing stream is computed from
// their spans; the receiver writes a summary with every span, so for it a
// missing stream is an error.
func summaryRef(ctx context.Context, run string, ref read.Ref) (*read.Ref, error) {
	for _, candidate := range ref.Runtime.Kinds.CaptureRefs(ref.TraceRef) {
		if candidate.Kind != spans.TracesKind {
			continue
		}
		_, err := ref.Runtime.Results.Backend.Meta(ctx, candidate.Stream)
		if err == nil {
			return &read.Ref{RunID: ref.RunID, Runtime: ref.Runtime, TraceRef: candidate}, nil
		}
		if !errors.Is(err, recordstore.ErrNotFound) {
			return nil, err
		}
	}
	if run == otelreceiver.SourceID {
		return nil, fmt.Errorf("the %s store holds spans (%s) but no summary stream, which it always keeps", run, ref.Stream)
	}
	logger.Debugf("run %s store %s has no summary stream; summarizing its spans instead", run, ref.Stream)
	return nil, nil
}

// recorded reads whole traces: those with a span in r's window, in every store
// of the selected runs, or exactly the traces o.IDs names.
func (s Service) recorded(ctx context.Context, r Request, o tracequery.ReadOptions) (_ []Span, err error) {
	stores, closeStores, err := s.openStores(ctx, r.Run)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, closeStores()) }()
	return readRecorded(ctx, stores, r, o)
}

// readRecorded is recorded over stores already open.
func readRecorded(ctx context.Context, stores []spanStore, r Request, o tracequery.ReadOptions) ([]Span, error) {
	reader := &spanReader{otlp: o.OTLP, perRun: map[string]int{}}
	if len(o.IDs) > 0 {
		return reader.byIDs(ctx, stores, o.IDs)
	}
	window, err := windowView(r, spans.WindowTracesView)
	if err != nil {
		return nil, err
	}
	return reader.byWindow(ctx, stores, window)
}

// openStores is every spans stream of the selected runs, or of all runs. A
// newly armed capture has no stream until it emits its first record.
func (s Service) openStores(ctx context.Context, runID string) ([]spanStore, func() error, error) {
	runs, err := telltale.List(telltale.ListOptions{DataDir: s.DataDir})
	if err != nil {
		return nil, nil, err
	}
	if runID != "" {
		run, err := telltale.Get(telltale.GetOptions{DataDir: s.DataDir, RunID: runID})
		if err != nil {
			return nil, nil, err
		}
		runs = []telltale.RunInfo{run}
	}
	var (
		stores     []spanStore
		selections []*read.Selection
	)
	closeAll := func() error {
		var errs []error
		for _, selection := range selections {
			errs = append(errs, selection.Close())
		}
		return errors.Join(errs...)
	}
	for _, run := range runs {
		if !slices.ContainsFunc(run.Captures, func(capture telltale.CaptureResult) bool { return capture.Kind == spans.Kind }) {
			continue
		}
		selection, err := read.Resolve(spans.Kind, read.Scope{DataDir: s.DataDir, Run: run.RunID})
		if err != nil {
			return nil, nil, errors.Join(err, closeAll())
		}
		selections = append(selections, selection)
		for _, ref := range selection.Refs {
			_, err := ref.Runtime.Results.Backend.Meta(ctx, ref.Stream)
			if errors.Is(err, recordstore.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, nil, errors.Join(err, closeAll())
			}
			summary, err := summaryRef(ctx, run.RunID, ref)
			if err != nil {
				return nil, nil, errors.Join(err, closeAll())
			}
			stores = append(stores, spanStore{run: run.RunID, ref: ref, summary: summary})
		}
	}
	return stores, closeAll, nil
}

// windowView reads, through one of the spans store's window views, the traces
// with a span in r's window, so no trace ID is bound.
func windowView(r Request, view string) (read.Query, error) {
	var bounds [2]string
	for index, bound := range []struct{ name, value string }{{"from", r.From}, {"until", r.Until}} {
		parsed, err := time.Parse(time.RFC3339Nano, bound.value)
		if err != nil {
			return read.Query{}, fmt.Errorf("%s: %w", bound.name, err)
		}
		bounds[index] = parsed.UTC().Format(spans.WindowTimeLayout)
	}
	return read.Query{All: true, View: view, ViewParams: map[string]any{
		spans.WindowFromParam: bounds[0], spans.WindowUntilParam: bounds[1],
	}}, nil
}

// idsQuery reads the rows of the traces ids through the by_trace_ids view of a
// spans or summaries stream. The IDs are one bound JSON text read by json_each,
// so no bound-variable limit applies, only SQLite's 1e9-byte string length.
func idsQuery(ids []string) (read.Query, error) {
	params, err := spans.TraceIDsViewParams(ids)
	if err != nil {
		return read.Query{}, err
	}
	return read.Query{All: true, View: spans.ByTraceIDsView, ViewParams: params}, nil
}

type spanReader struct {
	otlp   bool
	total  int
	perRun map[string]int
}

func (p *spanReader) byIDs(ctx context.Context, stores []spanStore, ids []string) ([]Span, error) {
	result := []Span{}
	for _, st := range stores {
		rows, err := p.readIDs(ctx, st, ids)
		if err != nil {
			return nil, err
		}
		result = append(result, rows...)
	}
	return result, nil
}

// byWindow reads each store's whole traces with a span in the window, then, per
// store, the spans of traces another store found that it has not returned.
func (p *spanReader) byWindow(ctx context.Context, stores []spanStore, window read.Query) ([]Span, error) {
	found := make([]map[string]bool, len(stores))
	all := map[string]bool{}
	result := []Span{}
	for index, st := range stores {
		rows, err := p.readStore(ctx, st, window)
		if err != nil {
			return nil, err
		}
		found[index] = map[string]bool{}
		for _, span := range rows {
			found[index][span.TraceID], all[span.TraceID] = true, true
		}
		result = append(result, rows...)
	}
	for index, st := range stores {
		var missing []string
		for id := range all {
			if !found[index][id] {
				missing = append(missing, id)
			}
		}
		slices.Sort(missing)
		rows, err := p.readIDs(ctx, st, missing)
		if err != nil {
			return nil, err
		}
		result = append(result, rows...)
	}
	return result, nil
}

func (p *spanReader) readIDs(ctx context.Context, st spanStore, ids []string) ([]Span, error) {
	if len(ids) == 0 {
		return []Span{}, nil
	}
	query, err := idsQuery(ids)
	if err != nil {
		return nil, err
	}
	return p.readStore(ctx, st, query)
}

// readStore reads one stream; the maxSpans guards cover the run and the whole read.
func (p *spanReader) readStore(ctx context.Context, st spanStore, query read.Query) ([]Span, error) {
	result := []Span{}
	for row, err := range read.Rows(ctx, []read.Ref{st.ref}, query) {
		if err != nil {
			return nil, err
		}
		span, err := spans.Decode(row)
		if err != nil {
			return nil, fmt.Errorf("run %s span: %w", st.run, err)
		}
		converted, err := otelreceiver.QuerySpan(span, p.otlp)
		if err != nil {
			return nil, fmt.Errorf("run %s span %s: %w", st.run, span.Key, err)
		}
		result = append(result, converted)
		p.total++
		p.perRun[st.run]++
		if p.perRun[st.run] > maxSpans {
			return nil, fmt.Errorf("run %s exceeds %d spans", st.run, maxSpans)
		}
		if p.total > maxSpans {
			return nil, fmt.Errorf("recorded spans exceed %d; select a run", maxSpans)
		}
	}
	return result, nil
}
