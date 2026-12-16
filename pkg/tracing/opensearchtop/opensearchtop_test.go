package opensearchtop_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/models"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/opensearchtop"
	"github.com/flanksource/telltale/pkg/tracing/tracingtest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestOpenSearchTop(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "OpenSearch Top Suite")
}

var _ = Describe("OpenSearch top inputs", func() {
	DescribeTable("validates source combinations", func(input, problem string) {
		err := opensearchtop.New(opensearchtop.Dependencies{}).ValidateParams(json.RawMessage(input))
		if problem == "" {
			Expect(err).NotTo(HaveOccurred())
		} else {
			Expect(err).To(MatchError(ContainSubstring(problem)))
		}
	},
		Entry("cluster", `{"connection":"search","poll":"250ms","top":15}`, ""),
		Entry("opaque ID", `{"connection":"search","queryId":"orders"}`, ""),
		Entry("profile", `{"profile":"orders","params":{"service":"example"}}`, ""),
		Entry("run", `{"runId":"dev20261130T000000Z","stream":"activity"}`, ""),
		Entry("missing source", `{}`, "exactly one"),
		Entry("conflicting sources", `{"connection":"search","profile":"orders"}`, "exactly one"),
		Entry("query ID on profile", `{"profile":"orders","queryId":"orders"}`, "requires a connection"),
		Entry("poll on run", `{"runId":"dev20261130T000000Z","poll":"1s"}`, "poll requires"),
		Entry("non-positive poll", `{"connection":"search","poll":"0s"}`, "positive duration"),
		Entry("limit on opaque ID capture", `{"connection":"search","queryId":"orders","top":15}`, "cluster-wide"),
	)
})

var _ = Describe("OpenSearch top connection capture", func() {
	It("correlates the exact opaque ID and leaves page progress missing", func() {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case request.URL.Path == "/_tasks":
				_, _ = fmt.Fprint(w, `{"tasks":[{"node":"node","id":1,"headers":{"X-Opaque-Id":"orders-extra"}},{"node":"node","id":2,"headers":{"X-Opaque-Id":"orders"}}]}`)
			case request.URL.Path == "/_cluster/health":
				_, _ = fmt.Fprint(w, `{"cluster_name":"fixture","status":"green"}`)
			case strings.HasPrefix(request.URL.Path, "/_nodes/"):
				_, _ = fmt.Fprint(w, `{"nodes":{}}`)
			default:
				http.NotFound(w, request)
			}
		}))
		DeferCleanup(server.Close)
		env := tracingtest.NewEnv(map[string]tracing.TracePlugin{opensearchtop.Kind: opensearchtop.New(opensearchtop.Dependencies{})})
		ctx := dbcontext.New().WithConnectionResolver(func(_ dbcontext.Context, _ string) (*models.Connection, error) {
			return &models.Connection{Name: "search", Type: models.ConnectionTypeOpenSearch, URL: server.URL}, nil
		})
		capture, err := env.Runtime.Start(ctx, tracing.StartRequest{Kind: opensearchtop.Kind, Params: json.RawMessage(`{"connection":"search","queryId":"orders"}`)})
		Expect(err).NotTo(HaveOccurred())
		capture.Session().Stop("spec complete")
		info := tracingtest.Ended(capture.Session())
		Expect(info.Error).To(BeEmpty())
		Expect(env.Rows(info)).To(ConsistOf(And(HaveKeyWithValue("taskId", "node:2"), HaveKeyWithValue("queryId", "orders"), HaveKeyWithValue("pages", BeNil()))))
	})
})
