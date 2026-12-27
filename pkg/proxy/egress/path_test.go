package egress_test

import (
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

var _ = Describe("The path of a request", func() {
	decide := func(path string) egress.Decision {
		GinkgoHelper()
		p := policy.EgressPolicy{Spec: policy.Spec{Endpoints: []string{"api"}, Policy: `@id("open") permit (principal, action, resource); @id("closed") forbid (principal, action, resource == Path::"/v2/secret");`}}
		p.Name = "all"
		d, err := egress.New(func(endpoint.Policy) (egress.Upstream, error) {
			return egress.Upstream{Type: "http", URL: "https://api.example.com", Transport: func() (http.RoundTripper, error) { return http.DefaultTransport, nil }}, nil
		}, []endpoint.Policy{{Name: "api", Connection: "connection://api", Match: []string{"/v2/**"}, Inject: endpoint.Inject{Mode: endpoint.InjectReplace}}}, []policy.EgressPolicy{p}, nil)
		Expect(err).NotTo(HaveOccurred())
		return d.Decide(&identity.Caller{Provider: "k8s", Subject: "coder"}, httptest.NewRequest(http.MethodGet, "https://api.example.com"+path, nil))
	}

	DescribeTable("is refused where a server could read it as another", func(path string) {
		decision := decide(path)
		Expect(decision.Status).To(Equal(http.StatusForbidden))
		Expect(decision.Reason).To(ContainSubstring("not canonical"))
	},
		Entry("dots", "/v2/a/../../v1"),
		Entry("escaped dots", "/v2/%2e%2e/v1"),
		Entry("a dot of two that is escaped", "/v2/.%2E/v1"),
		Entry("dots between escaped slashes", "/v2/a%2F..%2F..%2Fv1"),
		Entry("dots behind an escaped backslash", "/v2/a%5C..%5Cb"),
		Entry("a letter that a rule names, escaped", "/v2/%73ecret"),
		Entry("two slashes", "/v2//secret"),
	)

	DescribeTable("may have escapes that mean one thing", func(path string) {
		Expect(decide(path).Status).To(BeZero())
	},
		Entry("a space", "/v2/a%20b"),
		Entry("a slash in a name", "/v2/group%2Fproject"),
		Entry("dots in a name", "/v2/a..b%2Fc.d"),
		Entry("other scripts", "/v2/%C3%A9t%C3%A9"),
	)
})
