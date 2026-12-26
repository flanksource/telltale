package egress_test

import (
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

var _ = Describe("Cedar at an endpoint", func() {
	coder := &identity.Caller{Provider: "k8s", Subject: "coder", Claims: map[string]any{"team": "platform", "groups": []any{"eng"}}}
	person := &identity.Caller{Provider: "google", Subject: "1", Client: "https://app.example.com", Claims: map[string]any{"email": "ada@example.com", "email_verified": true}}
	addresses := map[string]string{"github": "https://api.github.com", "http": "https://api.example.com/base", "anthropic": "https://api.anthropic.com", "openai": "https://api.openai.com"}

	connect := func(p endpoint.Policy) (egress.Upstream, error) {
		return egress.Upstream{Type: p.Name, URL: addresses[p.Name], Transport: func() (http.RoundTripper, error) { return http.DefaultTransport, nil }}, nil
	}
	var endpoints []endpoint.Policy
	for name := range addresses {
		endpoints = append(endpoints, endpoint.Policy{Name: name, Connection: "connection://" + name, Inject: endpoint.Inject{Mode: endpoint.InjectReplace}})
	}
	document := func(name, rules string, on ...string) policy.EgressPolicy {
		p := policy.EgressPolicy{Spec: policy.Spec{Endpoints: on, Policy: rules}}
		p.Name = name
		return p
	}
	ask := func(caller *identity.Caller, request, body string, policies ...policy.EgressPolicy) egress.Decision {
		GinkgoHelper()
		d, err := egress.New(connect, endpoints, policies, nil)
		Expect(err).NotTo(HaveOccurred())
		method, address, _ := strings.Cut(request, " ")
		service, path, _ := strings.Cut(address, ":")
		return d.Decide(caller, httptest.NewRequest(method, addresses[service]+path, strings.NewReader(body)))
	}

	DescribeTable("knows what a request would do", func(request, body, action, resource string) {
		service, _, _ := strings.Cut(strings.Fields(request)[1], ":")
		permitted := ask(coder, request, body, document("p", `@id("r") permit (principal, action == Action::"`+action+`", resource == `+resource+`);`, service))
		Expect(permitted.Status).To(BeZero(), permitted.Reason)
		Expect(permitted.Rules).To(Equal([]string{"p/r"}))
		Expect(permitted.Reason).To(HavePrefix(action + " on "))
	},
		Entry("a GitHub operation", "POST github:/repos/acme/shop/pulls", "", "github:pulls/create", `Repository::"acme/shop"`),
		Entry("a repository in any spelling", "GET github:/repos/ACME/sh%6Fp", "", "github:repos/get", `Repository::"acme/shop"`),
		Entry("an organization", "GET github:/orgs/acme/repos", "", "github:repos/list-for-org", `Organization::"acme"`),
		Entry("the user", "GET github:/user", "", "github:users/get-authenticated", `GitHub::"user"`),
		Entry("something else on GitHub", "GET github:/rate_limit", "", "github:rate-limit/get", `GitHub::"other"`),
		Entry("an operation that is not known", "POST github:/repos/acme/shop/new-thing", "", "github:POST", `Repository::"acme/shop"`),
		Entry("a GraphQL query", "POST github:/graphql", `{"query":"{ viewer { login } }"}`, "github:graphql/query", `GitHub::"graphql"`),
		Entry("a GraphQL mutation called a query", "POST github:/graphql", `{"operationName":"query","query":"mutation query { x }"}`, "github:graphql/mutation", `GitHub::"graphql"`),
		Entry("an HTTP method and path, below the connection's address", "PUT http:/v1/orders/1", "", "http:PUT", `Path::"/v1/orders/1"`),
		Entry("a call to a model", "POST anthropic:/v1/messages", `{"model":"claude-haiku-5"}`, "anthropic:call", `Model::"claude-haiku-5"`),
		Entry("a list of models", "GET openai:/v1/models", "", "openai:read", `AI::"openai"`),
	)

	DescribeTable("decides for every target in the same words", func(request, body, group string) {
		everywhere := []string{"github", "http", "anthropic", "openai"}
		all := `@id("all") permit (principal, action, resource);`
		Expect(ask(coder, request, body, document("p", all, everywhere...)).Status).To(BeZero())
		for _, each := range []string{"read", "write", "delete", "call"} {
			decision := ask(coder, request, body, document("p", all+`@id("no") forbid (principal, action in Action::"`+each+`", resource);`, everywhere...))
			if each == group {
				Expect(decision.Rules).To(Equal([]string{"p/no"}))
				Expect(decision.Reason).To(HaveSuffix(" is forbidden by p/no"))
			} else {
				Expect(decision.Status).To(BeZero(), each)
			}
		}
	},
		Entry("reads", "GET github:/repos/acme/shop", "", "read"),
		Entry("writes", "PATCH http:/v1/orders/1", "", "write"),
		Entry("deletes on GitHub", "DELETE github:/repos/acme/shop", "", "delete"),
		Entry("deletes elsewhere", "DELETE http:/v1/orders/1", "", "delete"),
		Entry("calls of a model", "POST openai:/v1/responses", `{"model":"gpt"}`, "call"),
	)

	DescribeTable("knows the caller and the request", func(caller *identity.Caller, when string, allow bool) {
		decision := ask(caller, "GET http:/v1/orders", "", document("p", `@id("r") permit (principal, action, resource) when { `+when+` };`, "http"))
		Expect(decision.Status == 0).To(Equal(allow), decision.Reason)
	},
		Entry("by issuer and subject", coder, `principal == Workload::"k8s/coder"`, true),
		Entry("another issuer's", person, `principal == Workload::"k8s/coder"`, false),
		Entry("by a claim", coder, `principal.hasTag("team") && principal.getTag("team") == "platform"`, true),
		Entry("by a group", coder, `principal has groups && principal.groups.contains("eng")`, true),
		Entry("by a person's address", person, `principal is User && principal has email && principal.email == "ada@example.com"`, true),
		Entry("by the app they use", person, `context has client && context.client like "https://app.*"`, true),
		Entry("by the path", coder, `context.path like "/v1/*"`, true),
		Entry("by the method and endpoint", coder, `context.method == "GET" && context.endpoint == "http"`, true),
	)

	It("permits nothing by default, nor anybody that is not known", func() {
		all := document("p", `@id("all") permit (principal, action, resource);`, "github")
		Expect(ask(coder, "GET http:/v1/orders", "", all).Reason).To(Equal("http:GET on /v1/orders is not permitted to this caller by any EgressPolicy for http (default deny)"))
		Expect(ask(nil, "GET github:/user", "", all).Reason).To(ContainSubstring("default deny"))
	})

	It("lets any policy forbid what another permits", func() {
		decision := ask(coder, "GET github:/user", "", document("a", `@id("x") permit (principal, action, resource);`, "github"), document("b", `@id("x") forbid (principal, action, resource);`, "github"))
		Expect(decision.Rules).To(Equal([]string{"b/x"}))
	})

	DescribeTable("refuses at the start a rule that could never apply", func(rule, why string, on ...string) {
		p := document("p", `@id("r") forbid `+rule+`;`, on...)
		_, err := egress.New(connect, endpoints, []policy.EgressPolicy{p}, nil)
		Expect(err).To(MatchError(And(ContainSubstring("egress policy p"), ContainSubstring(why))))
	},
		Entry("on an action that does not exist", `(principal, action == Action::"github:pulls/creat", resource)`, "pulls/creat", "github"),
		Entry("on another type's action", `(principal, action == Action::"http:GET", resource)`, "http:GET", "github"),
		Entry("on a resource of another type", `(principal, action, resource == Model::"x")`, "Model", "github"),
		Entry("on a field that is not there", `(principal, action, resource) when { context.host == "x" }`, "host", "github"),
		Entry("on a claim that may be missing", `(principal, action, resource) when { principal.getTag("team") == "x" }`, "team", "github"),
		Entry("on a repository in capitals", `(principal, action, resource == Repository::"Acme/shop")`, "lowercase", "github"),
		Entry("on a repository without its owner", `(principal, action, resource) when { resource == Repository::"shop" }`, "owner/repository", "github"),
		Entry("on a part of GitHub that is not one", `(principal, action, resource == GitHub::"gist")`, `"gists"`, "github"),
		Entry("on a path without its slash", `(principal, action, resource == Path::"v1")`, "starts with /", "http"),
		Entry("on a caller without an issuer", `(principal == Workload::"coder", action, resource)`, "issuer and subject", "http"),
	)

	It("checks a policy for the endpoints of another proxy too", func() {
		_, err := egress.New(connect, endpoints, []policy.EgressPolicy{document("p", `@id("r") permit (principal, action == Action::"http:GET", resource);`, "github", "elsewhere")}, nil)
		Expect(err).NotTo(HaveOccurred())
		_, err = egress.New(connect, endpoints, []policy.EgressPolicy{document("p", `@id("r") permit (principal, action == Action::"http:GTE", resource);`, "github", "elsewhere")}, nil)
		Expect(err).To(MatchError(ContainSubstring("http:GTE")))
	})
})
