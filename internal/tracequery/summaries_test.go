package tracequery

import (
	"context"
	"fmt"
	"time"

	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/telltale/internal/otelreceiver"
	sdk "github.com/flanksource/telltale/sdk"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func receivedSpan(trace, id, parent string, at time.Time, durationMs float64, status string) sdk.Span {
	GinkgoHelper()
	span := sdk.Span{TraceID: trace, SpanID: id, ParentID: parent, Service: "svc-" + id, Operation: "op-" + id, StartedAt: at, DurationMs: durationMs, Status: status,
		Attributes: map[string]any{"http.method": "GET", "n": fmt.Sprint(len(id))}, Source: sdk.SpanSource{Type: sdk.SpanSourceOTLP}}
	Expect(span.Normalize()).To(Succeed())
	span.Digest = trace + "/" + id
	return span
}

func receive(dir string, spans ...sdk.Span) {
	GinkgoHelper()
	store, err := otelreceiver.OpenStore(otelreceiver.StoreOptions{DataDir: dir, Writable: true, Retention: 24 * time.Hour})
	Expect(err).NotTo(HaveOccurred())
	outcome, err := store.Persist(context.Background(), spans)
	Expect(err).NotTo(HaveOccurred())
	Expect(outcome.Accepted).To(Equal(int64(len(spans))))
	Expect(store.Close()).To(Succeed())
}

func windowed(at time.Time, request Request) Request {
	request.Source = "records"
	request.From = at.Add(-time.Second).Format(time.RFC3339Nano)
	request.Until = at.Add(30 * time.Second).Format(time.RFC3339Nano)
	return request
}

func searchedSpans(service Service, request Request) SearchResult {
	GinkgoHelper()
	found, err := service.recorded(context.Background(), request, tracequery.ReadOptions{Traces: true})
	Expect(err).NotTo(HaveOccurred())
	want, err := tracequery.Search(found, request)
	Expect(err).NotTo(HaveOccurred())
	return want
}

var _ = Describe("searching trace summaries", func() {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	DescribeTable("returns what searching the spans of the window's traces returns, whole", func(request Request) {
		dir := GinkgoT().TempDir()
		receive(dir,
			receivedSpan("trace-a", "root", "", at, 100, "ok"), receivedSpan("trace-a", "child", "root", at.Add(10*time.Millisecond), 40, "error"),
			receivedSpan("trace-a", "early", "root", at.Add(-time.Hour), 1, "ok"),
			receivedSpan("trace-b", "solo", "", at.Add(time.Second), 5, "ok"),
			receivedSpan("trace-c", "head", "", at.Add(2*time.Second), 900, "ok"), receivedSpan("trace-c", "tail", "head", at.Add(3*time.Second), 50, "ok"),
			receivedSpan("trace-out", "root", "", at.Add(time.Hour), 5, "ok"),
		)
		request = windowed(at, request)
		service := Service{DataDir: dir}
		want := searchedSpans(service, request)
		Expect(want.Total).To(BeNumerically(">", 0))
		got, err := service.Search(context.Background(), request)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(want))
	},
		Entry("everything", Request{}),
		Entry("an error status", Request{Statuses: Modes{"error": Include}}),
		Entry("a root operation", Request{Operations: Modes{"op-head": Include, "op-solo": Include}}),
		Entry("a span of a service in a duration range", Request{Services: Modes{"svc-tail": Include}, MinDuration: "40ms", MaxDuration: "60ms"}),
		Entry("a slow span and one of a service", Request{MinDuration: "800ms", And: []SpanFilter{{Services: Modes{"svc-tail": Include}}}}),
		Entry("multi-span traces, paged", Request{MinSpans: 2, Limit: 1, Offset: 1}),
		Entry("an any-span attribute", Request{Attributes: Modes{"n=5": Include}}),
		Entry("an excluded any-span attribute", Request{Attributes: Modes{"n=5": Exclude}, Statuses: Modes{"ok": Include}}),
	)

	It("computes summaries from the spans of a store with no summary stream, and merges a trace held by it and a summarised store", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		receive(dir, receivedSpan("trace-x", "a1", "", at, 5, "ok"), receivedSpan("trace-r", "r1", "", at, 5, "ok"))
		writeRun(ctx, dir, "run-b", "b-spans", at, []sdk.Span{
			recordedSpan(sdk.Span{TraceID: "trace-x", SpanID: "b1", ParentID: "a1", Service: "store", Operation: "b1", StartedAt: at.Add(-10 * time.Minute), DurationMs: 5, Status: "error"}),
			recordedSpan(sdk.Span{TraceID: "trace-x", SpanID: "b2", ParentID: "a1", Service: "store", Operation: "b2", StartedAt: at.Add(-20 * time.Minute), DurationMs: 5}),
			recordedSpan(sdk.Span{TraceID: "trace-z", SpanID: "z1", Service: "store", Operation: "z1", StartedAt: at.Add(time.Second), DurationMs: 5}),
			recordedSpan(sdk.Span{TraceID: "trace-old", SpanID: "o1", Service: "store", Operation: "o1", StartedAt: at.Add(-time.Hour), DurationMs: 5}),
		})
		service := Service{DataDir: dir}
		stores, closeStores, err := service.openStores(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(closeStores)
		kept := []bool{}
		for _, st := range stores {
			kept = append(kept, st.summary != nil)
		}
		Expect(kept).To(ConsistOf(true, false), "the receiver keeps summaries and the recorded run has none")
		request := windowed(at, Request{})
		got, err := service.Search(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(searchedSpans(service, request)))
		Expect(got.Traces).To(ConsistOf(
			And(HaveField("TraceID", "trace-x"), HaveField("SpanCount", 3), HaveField("Errors", 1), HaveField("StartedAt", at.Add(-20*time.Minute))),
			HaveField("TraceID", "trace-r"), HaveField("TraceID", "trace-z"),
		), "trace-old starts outside the window")
	})

	It("refuses a store whose summaries lack a trace its spans hold", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		receive(dir, receivedSpan("trace-a", "root", "", at, 5, "ok"))
		store, err := otelreceiver.OpenStore(otelreceiver.StoreOptions{DataDir: dir, Writable: true, Retention: 24 * time.Hour})
		Expect(err).NotTo(HaveOccurred())
		_, err = recordstore.AppendTyped(ctx, store.Runtime().Results.Backend, "received", "spans", []sdk.Span{receivedSpan("trace-b", "root", "", at, 5, "ok")})
		Expect(err).NotTo(HaveOccurred())
		Expect(store.Close()).To(Succeed())
		_, err = Service{DataDir: dir}.Search(ctx, windowed(at, Request{}))
		Expect(err).To(MatchError(ContainSubstring("trace-b")))
	})
})
