package otelreceiver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons/logger"
	"github.com/flanksource/telltale/pkg/traces/read"
	"github.com/flanksource/telltale/pkg/tracing/spans"
)

// backfillOptions size a backfill: ChunkSpans bounds the spans one write
// summarizes, and so the summaries held in memory at once, and LogEvery is how
// many summaries are written between progress logs.
type backfillOptions struct {
	ChunkSpans int
	LogEvery   int64
}

var defaultBackfill = backfillOptions{ChunkSpans: 20000, LogEvery: 100000}

var errChunkFull = errors.New("backfill chunk full")

// backfillChunk is the summaries of the spans one chunk of the scan read.
type backfillChunk struct {
	summaries map[string]tracequery.TraceSummary
	spans     int
	last      int64
}

// backfillSummaries rebuilds the trace summaries from the stored spans when
// their count is not the stored spans' trace count, and does nothing while it
// is: a complete store keeps the two equal, so a partial earlier backfill or a
// summary of no span is both repaired by one rebuild from scratch.
func (s *Store) backfillSummaries(ctx context.Context, options backfillOptions) error {
	if _, held, err := s.streamMeta(ctx, stream); err != nil || !held {
		return err
	}
	traces, err := s.countTraces(ctx)
	if err != nil {
		return err
	}
	summaries, _, err := s.streamMeta(ctx, SummaryStream)
	if err != nil || summaries.Total == traces {
		return err
	}
	return s.rebuildSummaries(ctx, options, traces, summaries.Total)
}

func (s *Store) rebuildSummaries(ctx context.Context, options backfillOptions, traces, held int64) error {
	logger.Infof("rebuilding trace summaries: %d traces, %d summaries held", traces, held)
	started := time.Now()
	if err := s.results.Backend.Delete(ctx, SummaryStream); err != nil && !errors.Is(err, recordstore.ErrNotFound) {
		return fmt.Errorf("clear trace summaries before the backfill: %w", err)
	}
	var after, written, loggedAt int64
	for {
		chunk, err := s.scanBackfillChunk(ctx, after, options.ChunkSpans)
		if err != nil {
			return err
		}
		if chunk.spans == 0 {
			break
		}
		if err := s.flushBackfillChunk(ctx, chunk); err != nil {
			return fmt.Errorf("backfill trace summaries of spans up to seq %d: %w", chunk.last, err)
		}
		after, written = chunk.last, written+int64(len(chunk.summaries))
		if written-loggedAt >= options.LogEvery {
			loggedAt = written
			logger.Infof("rebuilding trace summaries: %d written, spans scanned up to seq %d, %s elapsed", written, after, time.Since(started).Round(time.Second))
		}
	}
	logger.Infof("rebuilt trace summaries of %d traces in %s", traces, time.Since(started).Round(time.Millisecond))
	return nil
}

// countTraces is the distinct traces the spans stream holds.
func (s *Store) countTraces(ctx context.Context) (int64, error) {
	for row, err := range read.Rows(ctx, []read.Ref{s.spansRef()}, read.Query{All: true, View: spans.TraceCountView}) {
		if err != nil {
			return 0, err
		}
		count, err := rowInt64(row, "traces")
		if err != nil {
			return 0, fmt.Errorf("count received traces: %w", err)
		}
		return count, nil
	}
	return 0, fmt.Errorf("the %s view returned no row", spans.TraceCountView)
}

// scanBackfillChunk merges up to limit stored spans after seq after, in seq
// order, into their traces' summaries.
func (s *Store) scanBackfillChunk(ctx context.Context, after int64, limit int) (backfillChunk, error) {
	chunk := backfillChunk{summaries: map[string]tracequery.TraceSummary{}, last: after}
	err := s.results.Backend.Scan(ctx, stream, after, func(seq int64, row recordstore.Row) error {
		if chunk.spans >= limit {
			return errChunkFull
		}
		if err := mergeStoredSpan(chunk.summaries, row, seq); err != nil {
			return err
		}
		chunk.spans++
		chunk.last = seq
		return nil
	})
	if err != nil && !errors.Is(err, errChunkFull) {
		return backfillChunk{}, fmt.Errorf("read stored spans for the trace summary backfill: %w", err)
	}
	return chunk, nil
}

// mergeStoredSpan folds one stored span row into its trace's summary, failing
// with the span's key and seq when the row cannot be read.
func mergeStoredSpan(summaries map[string]tracequery.TraceSummary, row recordstore.Row, seq int64) error {
	key, _ := row["key"].(string)
	span, err := spans.Decode(query.Row(row))
	if err != nil {
		return fmt.Errorf("span %q at seq %d cannot be decoded: %w", key, seq, err)
	}
	converted, err := QuerySpan(span, false)
	if err != nil {
		return fmt.Errorf("span %q at seq %d cannot be restored from its native OTLP: %w", key, seq, err)
	}
	summaries[converted.TraceID] = tracequery.MergeSummary(summaries[converted.TraceID], converted)
	return nil
}

// flushBackfillChunk merges the chunk's summaries into those earlier chunks
// stored for the same traces and writes them.
func (s *Store) flushBackfillChunk(ctx context.Context, chunk backfillChunk) error {
	ids := slices.Sorted(maps.Keys(chunk.summaries))
	earlier, err := s.summaries(ctx, ids)
	if err != nil {
		return err
	}
	merged := make(map[string]tracequery.TraceSummary, len(ids))
	for _, summary := range earlier {
		merged[summary.TraceID] = summary
	}
	items := make([]tracequery.TraceSummary, len(ids))
	for index, id := range ids {
		items[index] = tracequery.MergeSummaries(merged[id], chunk.summaries[id])
	}
	entry, err := appendEntry(SummaryStream, spans.TracesKind, items)
	if err != nil {
		return err
	}
	return s.applyBatch(ctx, []recordstore.BatchEntry{entry})
}
