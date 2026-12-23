package otelreceiver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/telltale/pkg/traces/read"
	"github.com/flanksource/telltale/pkg/tracing/spans"
)

// expiryChunkTraces bounds the traces whose surviving spans are read at once.
const expiryChunkTraces = 500

var errScanDone = errors.New("scan done")

// expiryCutoff is the append time before which spans are trimmed. It sits a
// tenth of the retention (at most a minute) later than the retention strictly
// requires, so that the trim the span stream's own retention makes inside the
// next append, which is later still, finds nothing left to remove: every span
// that expires is one this pass saw and recomputed the summary of.
func (s *Store) expiryCutoff() time.Time {
	margin := min(s.options.Retention/10, time.Minute)
	return time.Now().Add(margin - s.options.Retention)
}

// expireSpans trims the expired spans and their traces' summaries, also when
// the last of them expires, and the stream with it, while it does.
func (s *Store) expireSpans(ctx context.Context) error {
	trimErr := s.trimExpiredSpans(ctx)
	if trimErr != nil && !errors.Is(trimErr, recordstore.ErrNotFound) {
		return trimErr
	}
	_, held, err := s.streamMeta(ctx, stream)
	if err != nil {
		return err
	}
	if held {
		return trimErr
	}
	return s.dropSummariesOfExpiredStream(ctx)
}

// trimExpiredSpans trims the spans appended before the cutoff and, in the same
// atomic batch, recomputes the summary of every trace that lost a span from
// the spans it still holds, deleting the summary of a trace left with none.
func (s *Store) trimExpiredSpans(ctx context.Context) error {
	before := s.expiryCutoff()
	last, found, err := s.results.Backend.LastSeqAppendedBefore(ctx, stream, before)
	if err != nil || !found {
		return err
	}
	expired, err := s.expiredTraces(ctx, last)
	if err != nil {
		return fmt.Errorf("find the traces of expired OTLP spans: %w", err)
	}
	surviving, err := s.survivingSummaries(ctx, expired, last)
	if err != nil {
		return fmt.Errorf("recompute summaries of traces with expired OTLP spans: %w", err)
	}
	entries, err := s.expiryEntries(ctx, before, expired, surviving)
	if err != nil {
		return err
	}
	if err := s.applyBatch(ctx, entries); err != nil {
		return fmt.Errorf("trim expired OTLP spans: %w", err)
	}
	return nil
}

// dropSummariesOfExpiredStream deletes every summary once the spans stream
// itself has expired, since no trace has a span left.
func (s *Store) dropSummariesOfExpiredStream(ctx context.Context) error {
	if err := s.results.Backend.Delete(ctx, SummaryStream); err != nil && !errors.Is(err, recordstore.ErrNotFound) {
		return fmt.Errorf("drop the trace summaries of the expired OTLP spans stream: %w", err)
	}
	return nil
}

// expiredTraces are the IDs of the traces having a span at or below seq last, sorted.
func (s *Store) expiredTraces(ctx context.Context, last int64) ([]string, error) {
	seen := map[string]struct{}{}
	err := s.results.Backend.Scan(ctx, stream, 0, func(seq int64, row recordstore.Row) error {
		if seq > last {
			return errScanDone
		}
		id, err := rowString(row, "traceId")
		if err != nil {
			return fmt.Errorf("span at seq %d: %w", seq, err)
		}
		seen[id] = struct{}{}
		return nil
	})
	if err != nil && !errors.Is(err, errScanDone) {
		return nil, err
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

// survivingSummaries is the summary of each of traces over its spans above seq
// last, those with any spans only.
func (s *Store) survivingSummaries(ctx context.Context, traces []string, last int64) (map[string]tracequery.TraceSummary, error) {
	result := map[string]tracequery.TraceSummary{}
	for chunk := range slices.Chunk(traces, expiryChunkTraces) {
		params, err := spans.TraceIDsViewParams(chunk)
		if err != nil {
			return nil, err
		}
		query := read.Query{All: true, View: spans.ByTraceIDsView, ViewParams: params}
		for row, err := range read.Rows(ctx, []read.Ref{s.spansRef()}, query) {
			if err != nil {
				return nil, err
			}
			if err := mergeSurvivor(result, row, last); err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}

// mergeSurvivor folds the span row into its trace's summary unless it is at or below seq last.
func mergeSurvivor(summaries map[string]tracequery.TraceSummary, row map[string]any, last int64) error {
	seq, err := rowInt64(row, "seq")
	if err != nil {
		return err
	}
	if seq <= last {
		return nil
	}
	span, err := spans.Decode(row)
	if err != nil {
		return fmt.Errorf("span at seq %d: %w", seq, err)
	}
	converted, err := QuerySpan(span, false)
	if err != nil {
		return fmt.Errorf("span %q at seq %d: %w", span.Key, seq, err)
	}
	summaries[converted.TraceID] = tracequery.MergeSummary(summaries[converted.TraceID], converted)
	return nil
}

// expiryEntries trim the spans, replace the summaries of surviving traces and
// delete those of traces left with no span.
func (s *Store) expiryEntries(ctx context.Context, before time.Time, expired []string, surviving map[string]tracequery.TraceSummary) ([]recordstore.BatchEntry, error) {
	entries := []recordstore.BatchEntry{{Op: recordstore.BatchTrim, Stream: stream, Before: before}}
	if len(surviving) > 0 {
		replaced := make([]tracequery.TraceSummary, 0, len(surviving))
		for _, id := range slices.Sorted(maps.Keys(surviving)) {
			replaced = append(replaced, surviving[id])
		}
		entry, err := appendEntry(SummaryStream, spans.TracesKind, replaced)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	gone := slices.DeleteFunc(slices.Clone(expired), func(id string) bool { _, kept := surviving[id]; return kept })
	if _, held, err := s.streamMeta(ctx, SummaryStream); err != nil || !held || len(gone) == 0 {
		return entries, err
	}
	return append(entries, recordstore.BatchEntry{Op: recordstore.BatchDeleteKeys, Stream: SummaryStream, Kind: spans.TracesKind, Keys: gone}), nil
}
