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
	want.AsOf = ""
	return want
}

// search is a search without the time it was made at.
func search(service Service, request Request) SearchResult {
	GinkgoHelper()
	got, err := service.Search(context.Background(), request)
	Expect(err).NotTo(HaveOccurred())
	Expect(got.AsOf).NotTo(BeEmpty())
	got.AsOf = ""
	return got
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
		Expect(search(service, request)).To(Equal(want))
	},
		Entry("everything", Request{}),
		Entry("an error status", Request{Statuses: Modes{"error": Include}}),
		Entry("a root operation", Request{Operations: Modes{"op-head": Include, "op-solo": Include}}),
		Entry("a span of a service in a duration range", Request{Services: Modes{"svc-tail": Include}, MinDuration: "40ms", MaxDuration: "60ms"}),
		Entry("a slow span and one of a service", Request{MinDuration: "800ms", And: []SpanFilter{{Services: Modes{"svc-tail": Include}}}}),
		Entry("multi-span traces", Request{MinSpans: 2}),
		Entry("an any-span attribute", Request{Attributes: Modes{"n=5": Include}}),
		Entry("an excluded any-span attribute", Request{Attributes: Modes{"n=5": Exclude}, Statuses: Modes{"ok": Include}}),
	)

	It("gives every trace once, newest first, by the token of the page before", func() {
		dir := GinkgoT().TempDir()
		for index, id := range []string{"trace-a", "trace-b", "trace-c"} {
			receive(dir, receivedSpan(id, "root", "", at.Add(time.Duration(index)*time.Second), 5, "ok"))
		}
		var pages [][]string
		for request := windowed(at, Request{Limit: 2}); ; {
			// Each request has a service of its own, as each of the server does.
			page, err := Service{DataDir: dir}.Search(context.Background(), request)
			Expect(err).NotTo(HaveOccurred())
			Expect(page.Total).To(Equal(3))
			var ids []string
			for _, trace := range page.Traces {
				ids = append(ids, trace.TraceID)
			}
			pages = append(pages, ids)
			if page.NextToken == "" {
				break
			}
			request = Request{Source: "records", ContinuationToken: page.NextToken}
		}
		Expect(pages).To(Equal([][]string{{"trace-c", "trace-b"}, {"trace-a"}}))
	})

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
		got := search(service, request)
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
