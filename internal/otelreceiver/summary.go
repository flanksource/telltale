package otelreceiver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/telltale/pkg/traces/read"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/spans"
	sdk "github.com/flanksource/telltale/sdk"
)

// SummaryStream holds one summary per received trace, beside the spans.
const SummaryStream = stream + "-" + spans.TracesResult

func (s *Store) summaryRef() read.Ref {
	return read.Ref{Runtime: s.runtime, TraceRef: tracing.TraceRef{Kind: spans.TracesKind, Stream: SummaryStream}}
}

func (s *Store) spansRef() read.Ref {
	return read.Ref{Runtime: s.runtime, TraceRef: tracing.TraceRef{Kind: spans.Kind, Stream: stream}}
}

// streamMeta is the metadata of a stream, false while nothing has been written to it.
func (s *Store) streamMeta(ctx context.Context, name string) (recordstore.Meta, bool, error) {
	meta, err := s.results.Backend.Meta(ctx, name)
	if errors.Is(err, recordstore.ErrNotFound) {
		return recordstore.Meta{}, false, nil
	}
	return meta, err == nil, err
}

// summaries are the stored summaries of the traces ids, those held only.
func (s *Store) summaries(ctx context.Context, ids []string) ([]tracequery.TraceSummary, error) {
	if _, held, err := s.streamMeta(ctx, SummaryStream); err != nil || !held {
		return nil, err
	}
	params, err := spans.TraceIDsViewParams(ids)
	if err != nil {
		return nil, err
	}
	result := []tracequery.TraceSummary{}
	query := read.Query{All: true, View: spans.ByTraceIDsView, ViewParams: params}
	for row, err := range read.Rows(ctx, []read.Ref{s.summaryRef()}, query) {
		if err != nil {
			return nil, err
		}
		summary, err := spans.DecodeSummary(row)
		if err != nil {
			return nil, err
		}
		result = append(result, summary)
	}
	return result, nil
}

// mergeSummaries folds the spans newly stored into each of their traces'
// stored summaries. Only spans that passed the store's dedupe reach it, so no
// span is merged twice: a retried span is a duplicate and a conflicting one is
// rejected before this point.
func (s *Store) mergeSummaries(ctx context.Context, stored []sdk.Span) ([]tracequery.TraceSummary, error) {
	byTrace := map[string][]tracequery.Span{}
	for _, span := range stored {
		converted, err := QuerySpan(span, false)
		if err != nil {
			return nil, err
		}
		byTrace[span.TraceID] = append(byTrace[span.TraceID], converted)
	}
	ids := slices.Sorted(maps.Keys(byTrace))
	existing, err := s.summaries(ctx, ids)
	if err != nil {
		return nil, err
	}
	held := make(map[string]tracequery.TraceSummary, len(existing))
	for _, summary := range existing {
		held[summary.TraceID] = summary
	}
	merged := make([]tracequery.TraceSummary, len(ids))
	for index, id := range ids {
		merged[index] = tracequery.MergeSummary(held[id], byTrace[id]...)
	}
	return merged, nil
}

// appendSpansAndSummaries writes the spans and their traces' summaries in one
// atomic batch: both are stored or neither is.
func (s *Store) appendSpansAndSummaries(ctx context.Context, stored []sdk.Span, summaries []tracequery.TraceSummary) error {
	spanEntry, err := appendEntry(stream, spans.Kind, stored)
	if err != nil {
		return err
	}
	summaryEntry, err := appendEntry(SummaryStream, spans.TracesKind, summaries)
	if err != nil {
		return err
	}
	return s.applyBatch(ctx, []recordstore.BatchEntry{spanEntry, summaryEntry})
}

// appendEntry appends items to a stream, failing the whole batch rather than
// skipping a row the stream already holds: the receiver is the stream's only
// writer and has deduplicated by key under its write lock, so a skip would
// mean the spans and their summaries disagree.
func appendEntry[T any](streamName, kind string, items []T) (recordstore.BatchEntry, error) {
	rows := make([]recordstore.Row, len(items))
	for index, item := range items {
		row, err := recordstore.EncodeRow(item)
		if err != nil {
			return recordstore.BatchEntry{}, fmt.Errorf("encode %s row %d: %w", streamName, index, err)
		}
		rows[index] = row
	}
	return recordstore.BatchEntry{Op: recordstore.BatchAppend, Stream: streamName, Kind: kind, Rows: rows, RefuseSkips: true}, nil
}

// applyBatch applies entries atomically and unrecorded: the receiver replays
// nothing, so a ledger row per write would only grow without bound.
func (s *Store) applyBatch(ctx context.Context, entries []recordstore.BatchEntry) error {
	result, err := s.results.Backend.AppendBatch(ctx, recordstore.Batch{Atomic: true, NoLedger: true, Entries: entries})
	if err != nil {
		return err
	}
	for index, entry := range result.Entries {
		if entry.Error != nil || (entries[index].Op == recordstore.BatchAppend && entry.Append == nil) {
			return fmt.Errorf("batch entry %d (%s %s) was not applied: %v", index, entries[index].Op, entries[index].Stream, entry.Error)
		}
	}
	return nil
}

// rowString reads a string column of a stored row, failing on any other type.
func rowString(row map[string]any, column string) (string, error) {
	value, ok := row[column].(string)
	if !ok {
		return "", fmt.Errorf("column %q is %T, not a string", column, row[column])
	}
	return value, nil
}

// rowInt64 reads an integral numeric column, failing on any other type or a fraction.
func rowInt64(row map[string]any, column string) (int64, error) {
	switch value := row[column].(type) {
	case int:
		return int64(value), nil
	case int64:
		return value, nil
	case float64:
		if value != math.Trunc(value) {
			return 0, fmt.Errorf("column %q is the fraction %v, not an integer", column, value)
		}
		return int64(value), nil
	case json.Number:
		return value.Int64()
	default:
		return 0, fmt.Errorf("column %q is %T, not a number", column, row[column])
	}
}
