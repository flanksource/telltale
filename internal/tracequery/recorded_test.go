package tracequery

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/pkg/traces"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/spans"
	sdk "github.com/flanksource/telltale/sdk"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func recordedSpan(span sdk.Span) sdk.Span {
	GinkgoHelper()
	Expect(span.Normalize()).To(Succeed())
	return span
}

var _ = Describe("recorded trace search", func() {
	It("queries SDK and OpenSearch spans through one record and reads the full trace outside the search window", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		at := time.Now().UTC().Add(-time.Minute)
		host, err := traces.Open(traces.OpenOptions{DataDir: dir, RunID: "run-search"})
		Expect(err).NotTo(HaveOccurred())
		sdkSource := sdk.SpanSource{Type: sdk.SpanSourceSDK}
		_, err = recordstore.AppendTyped(ctx, host.Runtime().Results.Backend, "sdk-spans", "spans", []sdk.Span{
			recordedSpan(sdk.Span{TraceID: "trace-a", SpanID: "root", Operation: "checkout", StartedAt: at, DurationMs: 100, Status: "ok", Resource: map[string]any{"service.name": "store"}, Source: sdkSource}),
			recordedSpan(sdk.Span{TraceID: "trace-a", SpanID: "child", ParentID: "root", Operation: "charge", StartedAt: at.Add(20 * time.Millisecond), DurationMs: 40, Status: "error", Resource: map[string]any{"service.name": "payments"}, Attributes: map[string]any{"order.id": "example"}, Source: sdkSource}),
		})
		Expect(err).NotTo(HaveOccurred())
		_, err = recordstore.AppendTyped(ctx, host.Runtime().Results.Backend, "imported-spans", "spans", []sdk.Span{
			recordedSpan(sdk.Span{TraceID: "trace-b", SpanID: "root-b", Service: "search", Operation: "lookup", StartedAt: at, DurationMs: 10, Source: sdk.SpanSource{Type: sdk.SpanSourceOpenSearch, Index: "index", ID: "1"}}),
		})
		Expect(err).NotTo(HaveOccurred())
		info := telltale.Result{RunID: host.RunID(), Dir: host.Dir(), StartedAt: at, EndedAt: time.Now(), Captures: []telltale.CaptureResult{
			{Kind: "spans", Ref: tracing.TraceRef{Kind: "spans", Stream: "sdk-spans"}}, {Kind: "spans", Ref: tracing.TraceRef{Kind: "spans", Stream: "imported-spans"}},
		}}
		data, err := json.Marshal(info)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(host.Dir(), telltale.ManifestFile), data, 0600)).To(Succeed())
		Expect(host.Close(ctx)).To(Succeed())
		service := Service{DataDir: dir}
		result, err := service.Search(ctx, Request{Source: "records", From: at.Add(10 * time.Millisecond).Format(time.RFC3339Nano), Until: at.Add(time.Second).Format(time.RFC3339Nano), Services: Modes{"payments": Include}})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Traces).To(HaveExactElements(And(HaveField("TraceID", "trace-a"), HaveField("SpanCount", 2), HaveField("DurationMs", float64(100)), HaveField("Errors", 1))))
		all, err := service.Search(ctx, Request{Source: "records", Lookback: "1h"})
		Expect(err).NotTo(HaveOccurred())
		Expect(all.Total).To(Equal(2))
		detail, err := service.Trace(ctx, Request{Source: "records"}, "trace-a")
		Expect(err).NotTo(HaveOccurred())
		Expect(detail.Spans).To(HaveLen(2))
		Expect(detail.Spans[1].Attributes).To(HaveKeyWithValue("order.id", "example"))
	})
	It("holds every filter to one span, takes others for another span, and offers what the spans have", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		at := time.Now().UTC().Add(-time.Minute)
		writeRun(ctx, dir, "run-a", "a-spans", at, []sdk.Span{
			recordedSpan(sdk.Span{TraceID: "trace-a", SpanID: "root", Service: "store", Operation: "checkout", StartedAt: at, DurationMs: 100, Status: "ok"}),
			recordedSpan(sdk.Span{TraceID: "trace-a", SpanID: "child", ParentID: "root", Service: "payments", Operation: "charge", StartedAt: at, DurationMs: 40, Status: "error"}),
		})
		service := Service{DataDir: dir}
		request := Request{Source: "records", Lookback: "1h", Operations: Modes{"checkout": Include}, Statuses: Modes{"error": Include}}
		apart, err := service.Search(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(apart.Total).To(BeZero(), "the span that failed is another one")
		request.Statuses, request.And = nil, []SpanFilter{{Statuses: Modes{"error": Include}}}
		together, err := service.Search(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(together.Traces).To(HaveExactElements(HaveField("TraceID", "trace-a")))

		offered, err := service.Lookup(ctx, request, Lookup{Filter: "operations"})
		Expect(err).NotTo(HaveOccurred())
		Expect(offered.Filters["operations"].Options).To(And(HaveLen(2), HaveKey("checkout"), HaveKey("charge")))
	})
	It("pushes the window down as fixed-width UTC bounds and names a bound that is not RFC 3339", func() {
		query, err := windowView(Request{From: "2026-10-05T11:00:00+02:00", Until: "2026-10-05T10:00:00.5Z"}, spans.WindowTraceIDsView)
		Expect(err).NotTo(HaveOccurred())
		Expect(query.View).To(Equal(spans.WindowTraceIDsView))
		Expect(query.ViewParams).To(Equal(map[string]any{spans.WindowFromParam: "2026-10-05T09:00:00.000000000Z", spans.WindowUntilParam: "2026-10-05T10:00:00.500000000Z"}))
		_, err = windowView(Request{From: "yesterday", Until: "2026-10-05T10:00:00Z"}, spans.WindowTracesView)
		Expect(err).To(MatchError(ContainSubstring("from")))
		_, err = windowView(Request{From: "2026-10-05T09:00:00Z", Until: "tomorrow"}, spans.WindowTracesView)
		Expect(err).To(MatchError(ContainSubstring("until")))
	})
	It("returns every span of a trace that starts in the window in one store and continues, out of window, in another run", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		at := time.Date(2026, 10, 5, 9, 30, 0, 0, time.UTC)
		span := func(trace, id string, started time.Time) sdk.Span {
			return recordedSpan(sdk.Span{TraceID: trace, SpanID: id, Service: "store", Operation: id, StartedAt: started, DurationMs: 5})
		}
		writeRun(ctx, dir, "run-a", "a-spans", at, []sdk.Span{span("trace-x", "a1", at)})
		writeRun(ctx, dir, "run-b", "b-spans", at, []sdk.Span{span("trace-x", "b1", at.Add(-10*time.Minute)), span("trace-x", "b2", at.Add(-20*time.Minute)), span("trace-y", "y1", at.Add(-10*time.Minute))})
		service := Service{DataDir: dir}
		request := Request{Source: "records", From: at.Add(-time.Second).Format(time.RFC3339Nano), Until: at.Add(time.Second).Format(time.RFC3339Nano)}
		found, err := service.recorded(ctx, request, tracequery.ReadOptions{Traces: true})
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(ConsistOf(HaveField("SpanID", "a1"), HaveField("SpanID", "b1"), HaveField("SpanID", "b2")))
		result, err := service.Search(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Traces).To(HaveExactElements(And(HaveField("TraceID", "trace-x"), HaveField("SpanCount", 3))))
	})
	It("reads more distinct traces than SQLite binds variables, by window and by ID", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		at := time.Date(2026, 10, 5, 9, 30, 0, 0, time.UTC)
		const traces = 33000
		batch := make([]sdk.Span, traces)
		ids := make([]string, traces)
		for i := range batch {
			ids[i] = fmt.Sprintf("trace-%05d", i)
			batch[i] = recordedSpan(sdk.Span{TraceID: ids[i], SpanID: "root", Service: "store", Operation: "load", StartedAt: at.Add(time.Duration(i) * time.Millisecond), DurationMs: 1})
		}
		writeRun(ctx, dir, "run-big", "big-spans", at, batch)
		service := Service{DataDir: dir}
		request := Request{Source: "records", From: at.Format(time.RFC3339Nano), Until: at.Add(time.Hour).Format(time.RFC3339Nano)}
		byWindow, err := service.recorded(ctx, request, tracequery.ReadOptions{Traces: true})
		Expect(err).NotTo(HaveOccurred())
		byID, err := service.recorded(ctx, Request{Source: "records"}, tracequery.ReadOptions{IDs: ids})
		Expect(err).NotTo(HaveOccurred())
		Expect([]int{len(byWindow), len(byID)}).To(Equal([]int{traces, traces}))
	})
})

func writeRun(ctx context.Context, dir, runID, stream string, at time.Time, spans []sdk.Span) {
	GinkgoHelper()
	host, err := traces.Open(traces.OpenOptions{DataDir: dir, RunID: runID})
	Expect(err).NotTo(HaveOccurred())
	_, err = recordstore.AppendTyped(ctx, host.Runtime().Results.Backend, stream, "spans", spans)
	Expect(err).NotTo(HaveOccurred())
	info := telltale.Result{RunID: host.RunID(), Dir: host.Dir(), StartedAt: at, EndedAt: at, Captures: []telltale.CaptureResult{
		{Kind: "spans", Ref: tracing.TraceRef{Kind: "spans", Stream: stream}},
	}}
	data, err := json.Marshal(info)
	Expect(err).NotTo(HaveOccurred())
	Expect(os.WriteFile(filepath.Join(host.Dir(), telltale.ManifestFile), data, 0600)).To(Succeed())
	Expect(host.Close(ctx)).To(Succeed())
}
