package tracequery

import (
	"context"
	"fmt"
	"iter"
	"maps"
	"slices"

	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/telltale/pkg/traces/read"
	"github.com/flanksource/telltale/pkg/tracing/spans"
)

// summariesFrom is the summary of every trace with a span starting in r's
// window, whole across stores: a trace held by several stores has a partial
// summary in each, and they merge as the spans would.
func summariesFrom(ctx context.Context, stores []spanStore, r Request) ([]tracequery.TraceSummary, error) {
	reader := &spanReader{perRun: map[string]int{}}
	windows, ids, err := reader.storeWindows(ctx, stores, r)
	if err != nil {
		return nil, err
	}
	merged := map[string]tracequery.TraceSummary{}
	holders := map[string][]int{}
	for index, st := range stores {
		found, err := st.summaries(ctx, reader, summaryScan{ids: ids, window: windows[index]})
		if err != nil {
			return nil, err
		}
		for _, summary := range found {
			merged[summary.TraceID] = tracequery.MergeSummaries(merged[summary.TraceID], summary)
			holders[summary.TraceID] = append(holders[summary.TraceID], index)
		}
	}
	if err := reader.resummarizeShared(ctx, stores, holders, merged); err != nil {
		return nil, err
	}
	result := make([]tracequery.TraceSummary, 0, len(ids))
	for _, id := range ids {
		result = append(result, merged[id])
	}
	return result, nil
}

// resummarizeShared replaces the merged summary of each trace that more than
// one store holds with one built from its spans, deduplicated as a search of
// the spans does: per-store summaries cannot tell a span stored twice from two
// spans, nor see two copies of a span disagree.
func (p *spanReader) resummarizeShared(ctx context.Context, stores []spanStore, holders map[string][]int, merged map[string]tracequery.TraceSummary) error {
	shared := map[int][]string{}
	for id, held := range holders {
		if len(held) > 1 {
			for _, index := range held {
				shared[index] = append(shared[index], id)
			}
		}
	}
	var all []Span
	for index, st := range stores {
		slices.Sort(shared[index])
		rows, err := p.readIDs(ctx, st, shared[index])
		if err != nil {
			return err
		}
		all = append(all, rows...)
	}
	rebuilt, err := tracequery.SummarizeSpans(all)
	if err != nil {
		return err
	}
	for id, summary := range rebuilt {
		merged[id] = summary
	}
	return nil
}

// storeWindow is what one store holds of the window: the IDs of the traces
// with a span starting in it and, for a store with no summaries, those traces'
// spans, which the window view reads in one pass.
type storeWindow struct {
	own   map[string]bool
	spans []Span
}

// windowQueries are r's window as reads of whole traces and of trace IDs.
type windowQueries struct{ traces, ids read.Query }

// storeWindows are the stores' windows and the sorted union of their trace IDs,
// narrowed to r's trace when it names one.
func (p *spanReader) storeWindows(ctx context.Context, stores []spanStore, r Request) ([]storeWindow, []string, error) {
	var queries windowQueries
	var err error
	if queries.traces, err = windowView(r, spans.WindowTracesView); err != nil {
		return nil, nil, err
	}
	if queries.ids, err = windowView(r, spans.WindowTraceIDsView); err != nil {
		return nil, nil, err
	}
	windows := make([]storeWindow, len(stores))
	union := map[string]bool{}
	for index, st := range stores {
		window, err := p.storeWindow(ctx, st, r, queries)
		if err != nil {
			return nil, nil, err
		}
		windows[index] = window
		for id := range window.own {
			union[id] = true
		}
	}
	return windows, slices.Sorted(maps.Keys(union)), nil
}

func (p *spanReader) storeWindow(ctx context.Context, st spanStore, r Request, queries windowQueries) (storeWindow, error) {
	switch {
	case r.TraceID != "":
		return p.traceWindow(ctx, st, r)
	case st.summary == nil:
		return p.spansWindow(ctx, st, queries.traces)
	}
	window := storeWindow{own: map[string]bool{}}
	for row, err := range read.Rows(ctx, []read.Ref{st.ref}, queries.ids) {
		if err != nil {
			return window, err
		}
		id, ok := row["traceId"].(string)
		if !ok || id == "" {
			return window, fmt.Errorf("run %s window trace ID row has no traceId: %v", st.run, row)
		}
		window.own[id] = true
	}
	return window, nil
}

func (p *spanReader) spansWindow(ctx context.Context, st spanStore, whole read.Query) (storeWindow, error) {
	found, err := p.readStore(ctx, st, whole)
	window := storeWindow{own: map[string]bool{}, spans: found}
	for _, span := range found {
		window.own[span.TraceID] = true
	}
	return window, err
}

// traceWindow reads only r's trace, by ID, and holds it when the store has a
// span of it in the window.
func (p *spanReader) traceWindow(ctx context.Context, st spanStore, r Request) (storeWindow, error) {
	window := storeWindow{own: map[string]bool{}}
	found, err := p.readIDs(ctx, st, []string{r.TraceID})
	if err != nil || !slices.ContainsFunc(found, func(span Span) bool { return tracequery.InWindow(span, r) }) {
		return window, err
	}
	window.own[r.TraceID] = true
	if st.summary == nil {
		window.spans = found
	}
	return window, nil
}

// summaryScan is what one search asks of a store's summaries: the traces ids
// (the union over all stores), of which window's own start in this store.
type summaryScan struct {
	ids    []string
	window storeWindow
}

// summaries are the summaries, within this store, of the traces ids that it
// holds spans of: the stored ones, or, for a store that keeps none, those the
// same merge builds from the spans of the traces.
func (st spanStore) summaries(ctx context.Context, reader *spanReader, scan summaryScan) ([]tracequery.TraceSummary, error) {
	if st.summary == nil {
		return st.computeSummaries(ctx, reader, scan)
	}
	if len(scan.ids) == 0 {
		return nil, nil
	}
	params, err := idsQuery(scan.ids)
	if err != nil {
		return nil, err
	}
	held, err := latestSummaries(st.run, read.Rows(ctx, []read.Ref{*st.summary}, params))
	if err != nil {
		return nil, err
	}
	if err := checkCovers(st, held, scan.window.own); err != nil {
		return nil, err
	}
	return slices.Collect(maps.Values(held)), nil
}

// latestSummaries is the summary of each trace in rows, which arrive in seq
// order. A paged read has no snapshot, so a summary replaced while it runs,
// which moves it to a new seq, can come back on a later page: the newest row of
// a trace is the one that holds all its spans.
func latestSummaries(run string, rows iter.Seq2[query.Row, error]) (map[string]tracequery.TraceSummary, error) {
	latest := map[string]tracequery.TraceSummary{}
	for row, err := range rows {
		if err != nil {
			return nil, err
		}
		summary, err := spans.DecodeSummary(row)
		if err != nil {
			return nil, fmt.Errorf("run %s: %w", run, err)
		}
		latest[summary.TraceID] = summary
	}
	return latest, nil
}

// computeSummaries summarizes, each span once, the spans of the traces st holds:
// its own window's, already read, then the traces the other stores found by ID.
func (st spanStore) computeSummaries(ctx context.Context, reader *spanReader, scan summaryScan) ([]tracequery.TraceSummary, error) {
	var elsewhere []string
	for _, id := range scan.ids {
		if !scan.window.own[id] {
			elsewhere = append(elsewhere, id)
		}
	}
	more, err := reader.readIDs(ctx, st, elsewhere)
	if err != nil {
		return nil, err
	}
	summarized, err := tracequery.SummarizeSpans(slices.Concat(scan.window.spans, more))
	if err != nil {
		return nil, fmt.Errorf("run %s: %w", st.run, err)
	}
	return slices.Collect(maps.Values(summarized)), nil
}

// checkCovers refuses a store whose summaries miss a trace its spans hold,
// which a summary-keeping store never does: each write stores both.
func checkCovers(st spanStore, found map[string]tracequery.TraceSummary, own map[string]bool) error {
	for id := range own {
		if _, ok := found[id]; !ok {
			return fmt.Errorf("run %s has spans of trace %s but no summary of it: its summaries are incomplete", st.run, id)
		}
	}
	return nil
}
