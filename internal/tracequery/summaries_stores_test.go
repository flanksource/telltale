package tracequery

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/telltale/internal/otelreceiver"
	"github.com/flanksource/telltale/pkg/tracing/spans"
	sdk "github.com/flanksource/telltale/sdk"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func summaryRow(summary tracequery.TraceSummary) query.Row {
	GinkgoHelper()
	encoded, err := json.Marshal(summary)
	Expect(err).NotTo(HaveOccurred())
	row := query.Row{}
	Expect(json.Unmarshal(encoded, &row)).To(Succeed())
	return row
}

func summaryRows(summaries ...tracequery.TraceSummary) func(func(query.Row, error) bool) {
	return func(yield func(query.Row, error) bool) {
		for _, summary := range summaries {
			if !yield(summaryRow(summary), nil) {
				return
			}
		}
	}
}

func traceIDsOf(result SearchResult) []string {
	ids := []string{}
	for _, trace := range result.Traces {
		ids = append(ids, trace.TraceID)
	}
	return ids
}

var _ = Describe("reading trace summaries from stores", func() {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	It("keeps the newest of a trace's summaries when a replacement is read again on a later page", func() {
		const traces = 5100
		var rows []tracequery.TraceSummary
		for i := range traces {
			rows = append(rows, tracequery.MergeSummary(tracequery.TraceSummary{}, tracequery.Span{TraceID: fmt.Sprintf("trace-%04d", i), SpanID: "root", StartedAt: at, DurationMs: 1}))
		}
		replaced := tracequery.MergeSummary(rows[0], tracequery.Span{TraceID: "trace-0000", SpanID: "child", ParentID: "root", StartedAt: at, DurationMs: 1})
		latest, err := latestSummaries("run", summaryRows(append(rows, replaced)...))
		Expect(err).NotTo(HaveOccurred())
		Expect(latest).To(HaveLen(traces))
		Expect(latest["trace-0000"].SpanCount).To(Equal(2), "the replacement counts once, not alongside the summary it replaced")
	})

	It("answers a search naming a trace by reading only that trace from each store, and only if a store has a span of it in the window", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		const noise = 2000
		received := []sdk.Span{receivedSpan("trace-t", "t1", "", at, 5, "ok"), receivedSpan("trace-t", "t2", "t1", at.Add(time.Millisecond), 5, "error"), receivedSpan("trace-t", "t3", "t1", at.Add(2*time.Millisecond), 5, "ok"),
			receivedSpan("trace-out", "root", "", at.Add(time.Hour), 5, "ok")}
		recorded := []sdk.Span{recordedSpan(sdk.Span{TraceID: "trace-t", SpanID: "r1", Service: "store", Operation: "r1", StartedAt: at.Add(3 * time.Millisecond), DurationMs: 5}), recordedSpan(sdk.Span{TraceID: "trace-t", SpanID: "r2", Service: "store", Operation: "r2", StartedAt: at.Add(-time.Hour), DurationMs: 5})}
		for i := range noise {
			id, runID := fmt.Sprintf("noise-r-%04d", i), fmt.Sprintf("noise-w-%04d", i)
			received = append(received, receivedSpan(id, "root", "", at.Add(time.Duration(i)*time.Millisecond), 1, "ok"))
			recorded = append(recorded, recordedSpan(sdk.Span{TraceID: runID, SpanID: "root", Service: "store", Operation: "noise", StartedAt: at.Add(time.Duration(i) * time.Millisecond), DurationMs: 1}))
		}
		receive(dir, received...)
		writeRun(ctx, dir, "run-b", "b-spans", at, recorded)
		service := Service{DataDir: dir}
		stores, closeStores, err := service.openStores(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(closeStores)
		request := windowed(at, Request{TraceID: "trace-t"})
		reader := &spanReader{perRun: map[string]int{}}
		_, ids, err := reader.storeWindows(ctx, stores, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(ids).To(Equal([]string{"trace-t"}))
		Expect(reader.total).To(Equal(5), "the 3 spans of the trace in the receiver and the 2 in the run, not the window's thousands")

		got, err := service.Search(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(searchedSpans(service, request)))
		Expect(got.Traces).To(HaveExactElements(And(HaveField("TraceID", "trace-t"), HaveField("SpanCount", 5), HaveField("Errors", 1))))
		outside, err := service.Search(ctx, windowed(at, Request{TraceID: "trace-out"}))
		Expect(err).NotTo(HaveOccurred())
		Expect(outside.Total).To(BeZero(), "trace-out has no span in the window")
	})

	Describe("a span held by two stores", func() {
		span := func(trace, id string, durationMs float64) sdk.Span {
			return recordedSpan(sdk.Span{TraceID: trace, SpanID: id, Service: "store", Operation: id, StartedAt: at.Add(time.Millisecond), DurationMs: durationMs})
		}

		It("counts an identical copy once, as searching the spans does", func() {
			ctx := context.Background()
			dir := GinkgoT().TempDir()
			writeRun(ctx, dir, "run-a", "a-spans", at, []sdk.Span{span("trace-d", "s1", 5), span("trace-d", "s2", 5)})
			writeRun(ctx, dir, "run-b", "b-spans", at, []sdk.Span{span("trace-d", "s1", 5), span("trace-d", "s3", 5)})
			service := Service{DataDir: dir}
			request := windowed(at, Request{})
			got, err := service.Search(ctx, request)
			Expect(err).NotTo(HaveOccurred())
			Expect(got).To(Equal(searchedSpans(service, request)))
			Expect(got.Traces).To(HaveExactElements(And(HaveField("TraceID", "trace-d"), HaveField("SpanCount", 3))))
		})

		It("refuses a conflicting copy, as searching the spans does", func() {
			ctx := context.Background()
			dir := GinkgoT().TempDir()
			writeRun(ctx, dir, "run-a", "a-spans", at, []sdk.Span{span("trace-c", "s1", 5)})
			writeRun(ctx, dir, "run-b", "b-spans", at, []sdk.Span{span("trace-c", "s1", 6)})
			service := Service{DataDir: dir}
			request := windowed(at, Request{})
			found, err := service.recorded(ctx, request, tracequery.ReadOptions{Traces: true})
			Expect(err).NotTo(HaveOccurred())
			_, err = tracequery.Search(found, request)
			Expect(err).To(MatchError(ContainSubstring("conflicting span")))
			_, err = service.Search(ctx, request)
			Expect(err).To(MatchError(ContainSubstring("conflicting span")))
		})
	})

	DescribeTable("takes a span exactly at From and refuses one exactly at Until, to the nanosecond", func(write func(dir string, spans []sdk.Span)) {
		from := time.Date(2026, 11, 30, 12, 0, 0, 123456789, time.UTC)
		until := from.Add(time.Second)
		dir := GinkgoT().TempDir()
		write(dir, []sdk.Span{
			receivedSpan("one-ns-before-from", "s", "", from.Add(-time.Nanosecond), 1, "ok"), receivedSpan("at-from", "s", "", from, 1, "ok"),
			receivedSpan("one-ns-before-until", "s", "", until.Add(-time.Nanosecond), 1, "ok"), receivedSpan("at-until", "s", "", until, 1, "ok"),
		})
		got, err := Service{DataDir: dir}.Search(context.Background(), Request{Source: "records", From: from.Format(time.RFC3339Nano), Until: until.Format(time.RFC3339Nano)})
		Expect(err).NotTo(HaveOccurred())
		Expect(traceIDsOf(got)).To(Equal([]string{"one-ns-before-until", "at-from"}))
		Expect(got.Total).To(Equal(2))
	},
		Entry("a summarised store", func(dir string, spans []sdk.Span) { receive(dir, spans...) }),
		Entry("a store with no summaries", func(dir string, spans []sdk.Span) {
			writeRun(context.Background(), dir, "run-b", "b-spans", at, spans)
		}),
	)

	It("refuses the receiver's store when its spans have no summary stream, which it always keeps", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		store, err := otelreceiver.OpenStore(otelreceiver.StoreOptions{DataDir: dir, Writable: true, Retention: 24 * time.Hour})
		Expect(err).NotTo(HaveOccurred())
		_, err = recordstore.AppendTyped(ctx, store.Runtime().Results.Backend, "received", spans.Kind, []sdk.Span{receivedSpan("trace-a", "root", "", at, 5, "ok")})
		Expect(err).NotTo(HaveOccurred())
		Expect(store.Close()).To(Succeed())
		_, err = Service{DataDir: dir}.Search(ctx, windowed(at, Request{}))
		Expect(err).To(MatchError(ContainSubstring("no summary stream")))
	})
})
