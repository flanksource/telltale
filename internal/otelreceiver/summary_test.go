package otelreceiver

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/sqlite"
	"github.com/flanksource/telltale/pkg/tracing/spans"
	sdk "github.com/flanksource/telltale/sdk"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func summarySpan(trace, id, parent string, at time.Time, durationMs float64, status string) sdk.Span {
	GinkgoHelper()
	span := sdk.Span{TraceID: trace, SpanID: id, ParentID: parent, Service: "checkout", Operation: "op-" + id, StartedAt: at, DurationMs: durationMs, Status: status,
		Attributes: map[string]any{"http.method": "GET"}, Source: sdk.SpanSource{Type: sdk.SpanSourceOTLP}}
	Expect(span.Normalize()).To(Succeed())
	span.Digest = fmt.Sprintf("%s/%s/%v", trace, id, durationMs)
	return span
}

func summaryOracle(received ...sdk.Span) tracequery.TraceSummary {
	GinkgoHelper()
	var merged tracequery.TraceSummary
	for _, span := range received {
		converted, err := QuerySpan(span, false)
		Expect(err).NotTo(HaveOccurred())
		merged = tracequery.MergeSummary(merged, converted)
	}
	return merged
}

func storedSummaries(store *Store, ids ...string) map[string]tracequery.TraceSummary {
	GinkgoHelper()
	found, err := store.summaries(context.Background(), ids)
	Expect(err).NotTo(HaveOccurred())
	result := map[string]tracequery.TraceSummary{}
	for _, summary := range found {
		result[summary.TraceID] = summary
	}
	return result
}

var _ = Describe("per-trace summaries kept at ingest", func() {
	var (
		store *Store
		at    = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	)
	openWritable := func(retention time.Duration) {
		GinkgoHelper()
		var err error
		store, err = OpenStore(StoreOptions{DataDir: GinkgoT().TempDir(), Retention: retention, Writable: true})
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(store.Close)
	}

	It("merges each batch's new spans into the trace's one stored summary, counting a retried or conflicting span once at most", func() {
		openWritable(time.Hour)
		ctx := context.Background()
		root := summarySpan("trace-a", "root", "", at, 100, "ok")
		child := summarySpan("trace-a", "child", "root", at.Add(10*time.Millisecond), 40, "error")
		other := summarySpan("trace-b", "solo", "", at.Add(time.Second), 5, "ok")
		_, err := store.Persist(ctx, []sdk.Span{root, other})
		Expect(err).NotTo(HaveOccurred())
		_, err = store.Persist(ctx, []sdk.Span{child, root})
		Expect(err).NotTo(HaveOccurred())
		conflicting := root
		conflicting.Digest = "other-content"
		outcome, err := store.Persist(ctx, []sdk.Span{conflicting})
		Expect(err).NotTo(HaveOccurred())
		Expect(outcome.Rejected).To(Equal(int64(1)))
		Expect(storedSummaries(store, "trace-a", "trace-b")).To(Equal(map[string]tracequery.TraceSummary{
			"trace-a": summaryOracle(root, child), "trace-b": summaryOracle(other),
		}))
		meta, err := store.results.Backend.Meta(ctx, SummaryStream)
		Expect(err).NotTo(HaveOccurred())
		Expect(meta.Total).To(Equal(int64(2)), "a replaced summary leaves one row per trace")
		Expect(meta.HighSeq).To(BeNumerically(">", meta.Total), "the replacement is appended after the high seq, leaving the replaced seq behind")
	})

	It("writes spans and summaries in one atomic batch, so a refused summary leaves no spans", func() {
		openWritable(time.Hour)
		ctx := context.Background()
		row, err := recordstore.EncodeRow(summarySpan("trace-a", "root", "", at, 1, "ok"))
		Expect(err).NotTo(HaveOccurred())
		_, err = store.results.Backend.AppendBatch(ctx, recordstore.Batch{ID: "atomic-probe", Atomic: true, Producer: recordstore.Producer{Instance: "test", Seq: 1}, Entries: []recordstore.BatchEntry{
			{Op: recordstore.BatchAppend, Stream: stream, Kind: spans.Kind, Rows: []recordstore.Row{row}},
			{Op: recordstore.BatchAppend, Stream: SummaryStream, Kind: "no_such_kind", Rows: []recordstore.Row{row}},
		}})
		Expect(err).To(HaveOccurred())
		_, err = store.results.Backend.Meta(ctx, stream)
		Expect(err).To(MatchError(recordstore.ErrNotFound))
	})

	It("backfills summaries from the stored spans when a writable store opens without them, and only then", func() {
		options := StoreOptions{DataDir: GinkgoT().TempDir(), Retention: time.Hour, Writable: true}
		var err error
		store, err = OpenStore(options)
		Expect(err).NotTo(HaveOccurred())
		root := summarySpan("trace-a", "root", "", at, 100, "ok")
		child := summarySpan("trace-a", "child", "root", at.Add(10*time.Millisecond), 40, "error")
		other := summarySpan("trace-b", "solo", "", at.Add(time.Second), 5, "ok")
		converted, err := normalize(exampleRequest(), DefaultOptions())
		Expect(err).NotTo(HaveOccurred())
		native := converted.Spans[0]
		Expect(native.Native).NotTo(BeEmpty(), "a received span keeps its native OTLP, which the summary's root attributes come from")
		_, err = recordstore.AppendTyped(context.Background(), store.results.Backend, stream, spans.Kind, []sdk.Span{root, child, other, native})
		Expect(err).NotTo(HaveOccurred())
		_, err = store.results.Backend.Meta(context.Background(), SummaryStream)
		Expect(err).To(MatchError(recordstore.ErrNotFound))
		Expect(store.Close()).To(Succeed())
		store, err = OpenStore(options)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(store.Close)
		Expect(storedSummaries(store, "trace-a", "trace-b", native.TraceID)).To(Equal(map[string]tracequery.TraceSummary{
			"trace-a": summaryOracle(root, child), "trace-b": summaryOracle(other), native.TraceID: summaryOracle(native),
		}))
		before, err := store.results.Backend.Meta(context.Background(), SummaryStream)
		Expect(err).NotTo(HaveOccurred())
		Expect(store.Close()).To(Succeed())
		store, err = OpenStore(options)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(store.Close)
		after, err := store.results.Backend.Meta(context.Background(), SummaryStream)
		Expect(err).NotTo(HaveOccurred())
		Expect(after.HighSeq).To(Equal(before.HighSeq), "a complete summary stream is not rebuilt")
	})

	It("trims the summaries of expired spans in the same retention pass as the spans", func() {
		openWritable(400 * time.Millisecond)
		ctx := context.Background()
		old := summarySpan("trace-old", "root", "", at, 1, "ok")
		_, err := store.Persist(ctx, []sdk.Span{old})
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() int {
			fresh := summarySpan(fmt.Sprintf("trace-%d", time.Now().UnixNano()), "root", "", at, 1, "ok")
			_, err := store.Persist(ctx, []sdk.Span{fresh})
			Expect(err).NotTo(HaveOccurred())
			return len(storedSummaries(store, "trace-old"))
		}).WithTimeout(5 * time.Second).WithPolling(100 * time.Millisecond).Should(BeZero())
		meta, err := store.results.Backend.Meta(ctx, SummaryStream)
		Expect(err).NotTo(HaveOccurred())
		spanMeta, err := store.results.Backend.Meta(ctx, stream)
		Expect(err).NotTo(HaveOccurred())
		Expect(meta.Total).To(Equal(spanMeta.Total), "one summary per stored span here, none for the expired trace")
	})

	expectPartialExpiry := func() {
		GinkgoHelper()
		ctx := context.Background()
		a := summarySpan("trace-p", "a", "", at, 10, "ok")
		b := summarySpan("trace-p", "b", "a", at.Add(time.Second), 5, "error")
		time.Sleep(800 * time.Millisecond)
		_, err := store.Persist(ctx, []sdk.Span{b})
		Expect(err).NotTo(HaveOccurred())
		Expect(storedSummaries(store, "trace-p")["trace-p"].SpanCount).To(Equal(2))
		Eventually(func() int {
			filler := summarySpan(fmt.Sprintf("filler-%d", time.Now().UnixNano()), "root", "", at, 1, "ok")
			_, err := store.Persist(ctx, []sdk.Span{filler})
			Expect(err).NotTo(HaveOccurred())
			return storedSummaries(store, "trace-p")["trace-p"].SpanCount
		}).WithTimeout(3 * time.Second).WithPolling(50 * time.Millisecond).Should(Equal(1))
		Expect(storedSummaries(store, "trace-p")["trace-p"]).To(Equal(summaryOracle(b)))
		outcome, err := store.Persist(ctx, []sdk.Span{a})
		Expect(err).NotTo(HaveOccurred())
		Expect(outcome.Accepted).To(Equal(int64(1)), "a retry of an expired span is stored again")
		Expect(storedSummaries(store, "trace-p")["trace-p"]).To(Equal(summaryOracle(b, a)), "and counted once")
	}

	It("recomputes a trace's summary from its surviving spans when only some expire, and counts a late retry of an expired span once", func() {
		openWritable(1500 * time.Millisecond)
		_, err := store.Persist(context.Background(), []sdk.Span{summarySpan("trace-p", "a", "", at, 10, "ok")})
		Expect(err).NotTo(HaveOccurred())
		expectPartialExpiry()
	})

	It("expires the spans of a backfilled summary by the same rules, leaving no ghost", func() {
		options := StoreOptions{DataDir: GinkgoT().TempDir(), Retention: 1500 * time.Millisecond, Writable: true}
		var err error
		store, err = OpenStore(options)
		Expect(err).NotTo(HaveOccurred())
		_, err = recordstore.AppendTyped(context.Background(), store.results.Backend, stream, spans.Kind, []sdk.Span{summarySpan("trace-p", "a", "", at, 10, "ok")})
		Expect(err).NotTo(HaveOccurred())
		Expect(store.Close()).To(Succeed())
		store, err = OpenStore(options)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(store.Close)
		Expect(storedSummaries(store, "trace-p")["trace-p"].SpanCount).To(Equal(1))
		expectPartialExpiry()
	})

	It("leaves no batch ledger rows however many persists are made", func() {
		options := StoreOptions{DataDir: GinkgoT().TempDir(), Retention: time.Hour, Writable: true}
		var err error
		store, err = OpenStore(options)
		Expect(err).NotTo(HaveOccurred())
		for index := range 5 {
			_, err = store.Persist(context.Background(), []sdk.Span{summarySpan("trace-a", fmt.Sprintf("span-%d", index), "", at, 1, "ok")})
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(store.Close()).To(Succeed())
		database, err := sql.Open("sqlite", "file:"+sqlite.VersionedPath(StorePath(options.DataDir))+"?mode=ro")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(database.Close)
		var ledger int
		Expect(database.QueryRow(`SELECT COUNT(*) FROM record_spool_batches`).Scan(&ledger)).To(Succeed())
		Expect(ledger).To(BeZero())
	})

	It("refuses, and rolls back, a write that would skip a span the store already holds", func() {
		openWritable(time.Hour)
		ctx := context.Background()
		root := summarySpan("trace-a", "root", "", at, 100, "ok")
		_, err := store.Persist(ctx, []sdk.Span{root})
		Expect(err).NotTo(HaveOccurred())
		err = store.appendSpansAndSummaries(ctx, []sdk.Span{root}, []tracequery.TraceSummary{summaryOracle(root, root)})
		Expect(err).To(HaveOccurred())
		Expect(storedSummaries(store, "trace-a")["trace-a"]).To(Equal(summaryOracle(root)))
	})

	It("backfills across chunk boundaries, merging a trace's spans split between chunks", func() {
		openWritable(time.Hour)
		ctx := context.Background()
		a1, b1 := summarySpan("trace-a", "a1", "", at, 10, "ok"), summarySpan("trace-b", "b1", "", at.Add(time.Second), 5, "ok")
		a2, b2 := summarySpan("trace-a", "a2", "a1", at.Add(2*time.Second), 7, "error"), summarySpan("trace-b", "b2", "b1", at.Add(3*time.Second), 3, "ok")
		a3 := summarySpan("trace-a", "a3", "a1", at.Add(4*time.Second), 1, "ok")
		_, err := recordstore.AppendTyped(ctx, store.results.Backend, stream, spans.Kind, []sdk.Span{a1, b1, a2, b2, a3})
		Expect(err).NotTo(HaveOccurred())
		Expect(store.backfillSummaries(ctx, backfillOptions{ChunkSpans: 2, LogEvery: 1})).To(Succeed())
		Expect(storedSummaries(store, "trace-a", "trace-b")).To(Equal(map[string]tracequery.TraceSummary{
			"trace-a": summaryOracle(a1, a2, a3), "trace-b": summaryOracle(b1, b2),
		}))
		meta, err := store.results.Backend.Meta(ctx, SummaryStream)
		Expect(err).NotTo(HaveOccurred())
		Expect(meta.Total).To(Equal(int64(2)))
	})

	It("fails a backfill naming the span key and seq of a span it cannot restore", func() {
		openWritable(time.Hour)
		ctx := context.Background()
		broken := summarySpan("trace-a", "broken", "", at, 1, "ok")
		broken.Native = "not-base64!"
		_, err := recordstore.AppendTyped(ctx, store.results.Backend, stream, spans.Kind, []sdk.Span{broken})
		Expect(err).NotTo(HaveOccurred())
		err = store.backfillSummaries(ctx, backfillOptions{ChunkSpans: 10, LogEvery: 1})
		Expect(err).To(MatchError(And(ContainSubstring(broken.Key), ContainSubstring("seq 1"))))
	})
})
