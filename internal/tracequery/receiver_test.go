package tracequery

import (
	"context"
	"strings"
	"time"

	"github.com/flanksource/commons-db/query/tracequery"
	"github.com/flanksource/commons-db/recordstore/sqlite"
	"github.com/flanksource/telltale/internal/otelreceiver"
	"github.com/flanksource/telltale/internal/storage"
	"github.com/flanksource/telltale/pkg/agentclient"
	"github.com/flanksource/telltale/pkg/credentials/apitoken"
	"github.com/flanksource/telltale/pkg/datadir"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
)

func receivedTrace(at time.Time) ptraceotlp.ExportRequest {
	request := ptraceotlp.NewExportRequest()
	resource := request.Traces().ResourceSpans().AppendEmpty()
	resource.Resource().Attributes().PutStr("service.name", "checkout")
	resource.Resource().Attributes().PutInt("replicas", 3)
	scope := resource.ScopeSpans().AppendEmpty()
	scope.Scope().SetName("example-http")
	spans := scope.Spans()
	root := spans.AppendEmpty()
	root.SetTraceID(pcommon.TraceID{7})
	root.SetSpanID(pcommon.SpanID{1})
	root.SetName("order")
	root.Attributes().PutStr("http.method", "POST")
	root.SetStartTimestamp(pcommon.NewTimestampFromTime(at))
	root.SetEndTimestamp(root.StartTimestamp() + pcommon.Timestamp(120*time.Millisecond))
	child := spans.AppendEmpty()
	child.SetTraceID(pcommon.TraceID{7})
	child.SetSpanID(pcommon.SpanID{2})
	child.SetParentSpanID(pcommon.SpanID{1})
	child.SetName("charge")
	child.SetStartTimestamp(pcommon.NewTimestampFromTime(at.Add(20 * time.Millisecond)))
	child.SetEndTimestamp(child.StartTimestamp() + pcommon.Timestamp(60*time.Millisecond))
	child.Status().SetCode(ptrace.StatusCodeError)
	child.Attributes().PutInt("large.integer", 9007199254740993)
	return request
}

var _ = Describe("received traces through the receiver pseudo-run", func() {
	It("searches run=receiver with the window pushed down, then reads whole traces with exact native values", func() {
		ctx := context.Background()
		dir := GinkgoT().TempDir()
		store, err := otelreceiver.OpenStore(otelreceiver.StoreOptions{DataDir: dir, Writable: true, Retention: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		at := time.Now().UTC().Add(-time.Minute)
		receiver, err := otelreceiver.New(otelreceiver.Config{Store: store, Options: otelreceiver.DefaultOptions(), Verifier: apitoken.NewVerifier(agentclient.NewTokenStore([]datadir.ConfigDir{{Name: datadir.ConfigGlobal, Dir: dir}}).Lookup)})
		Expect(err).NotTo(HaveOccurred())
		response, err := receiver.Export(ctx, receivedTrace(at))
		Expect(err).NotTo(HaveOccurred())
		Expect(response.PartialSuccess().RejectedSpans()).To(BeZero())
		Expect(receiver.Stop(ctx)).To(Succeed())
		Expect(store.Close()).To(Succeed())

		service := Service{DataDir: dir}
		window := Request{Source: "records", Run: otelreceiver.SourceID, From: at.Add(10 * time.Millisecond).Format(time.RFC3339Nano), Until: at.Add(time.Second).Format(time.RFC3339Nano)}
		window.Operations, window.Statuses, window.MinDuration = Modes{"order": Include}, Modes{"error": Include}, "100ms"
		result, err := service.Search(ctx, window)
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Traces).To(HaveExactElements(And(HaveField("SpanCount", 2), HaveField("DurationMs", float64(120)), HaveField("Errors", 1),
			HaveField("Scope", "example-http"), HaveField("Tags", map[string]string{"http.method": "POST"}),
			HaveField("ProcessTags", map[string]string{"service.name": "checkout", "replicas": "3"}))))
		detail, err := service.Trace(ctx, Request{Source: "records", Run: otelreceiver.SourceID}, pcommon.TraceID{7}.String())
		Expect(err).NotTo(HaveOccurred())
		Expect(detail.Spans).To(HaveLen(2))
		Expect(detail.Spans).To(HaveEach(SatisfyAll(HaveField("Resource", HaveKeyWithValue("replicas", int64(3))), HaveField("OTLP", Not(BeEmpty())))))
		Expect(detail.Spans).To(ContainElement(HaveField("Attributes", HaveKeyWithValue("large.integer", int64(9007199254740993)))))
		windowed, err := service.recorded(ctx, window, tracequery.ReadOptions{Traces: true})
		Expect(err).NotTo(HaveOccurred())
		Expect(windowed).To(HaveLen(2))
		Expect(windowed).To(HaveEach(SatisfyAll(HaveField("OTLP", BeEmpty()), HaveField("Resource", HaveKeyWithValue("replicas", int64(3))))))
	})
	DescribeTable("counts one query against the receiver store per search request",
		func(serving bool) {
			dir := GinkgoT().TempDir()
			store, err := otelreceiver.OpenStore(otelreceiver.StoreOptions{DataDir: dir, Writable: true, Retention: time.Hour})
			Expect(err).NotTo(HaveOccurred())
			at := time.Now().UTC().Add(-time.Minute)
			receiver, err := otelreceiver.New(otelreceiver.Config{Store: store, Options: otelreceiver.DefaultOptions(), Verifier: apitoken.NewVerifier(agentclient.NewTokenStore([]datadir.ConfigDir{{Name: datadir.ConfigGlobal, Dir: dir}}).Lookup)})
			Expect(err).NotTo(HaveOccurred())
			_, err = receiver.Export(context.Background(), receivedTrace(at))
			Expect(err).NotTo(HaveOccurred())
			Expect(receiver.Stop(context.Background())).To(Succeed())
			if !serving {
				Expect(store.Close()).To(Succeed())
			} else {
				DeferCleanup(store.Close)
			}

			window := Request{Source: "records", Run: otelreceiver.SourceID, From: at.Add(-time.Second).Format(time.RFC3339Nano), Until: at.Add(time.Second).Format(time.RFC3339Nano)}
			_, err = Service{DataDir: dir}.Search(storage.WithQuery(context.Background()), window)
			Expect(err).NotTo(HaveOccurred())

			stores, err := storage.Service{DataDir: dir, ReceiverActive: otelreceiver.Receiving}.List(context.Background())
			Expect(err).NotTo(HaveOccurred())
			Expect(stores).NotTo(BeEmpty())
			queries, err := sqlite.ReadActivity(context.Background(), strings.TrimSuffix(stores[0].Path, ".sqlite")+".activity.sqlite", at.Add(-time.Hour), at.Add(time.Hour))
			Expect(err).NotTo(HaveOccurred())
			var counted int64
			for _, minute := range queries.Minutes {
				counted += minute.Count
			}
			Expect(counted).To(Equal(int64(1)))
		},
		Entry("through the store the receiving process serves", true),
		Entry("through a store a reader opens", false),
	)
	It("offers no special receiver source", func() {
		_, err := (Service{DataDir: GinkgoT().TempDir()}).Search(context.Background(), Request{Source: otelreceiver.SourceID})
		Expect(err).To(MatchError(ContainSubstring("trace source catalog is not configured")))
	})
})
