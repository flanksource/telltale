package egress_test

import (
	"context"
	"encoding/json/jsontext"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func TestEgress(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Egress")
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func evaluate(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
	return transform.Evaluate(expression, variables)
}

var _ = Describe("A policy's transforms", func() {
	var sent *http.Request
	coder := &identity.Caller{Provider: "k8s", Subject: "coder"}

	upstream := func(name string) roundTripper {
		return func(r *http.Request) (*http.Response, error) {
			sent = r
			r.Header.Set("Authorization", "Bearer "+name)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"key":"k","ok":true}`)), ContentLength: -1}, nil
		}
	}
	connect := func(p endpoint.Policy) (egress.Upstream, error) {
		kind, url := "http", "https://api.example.com"
		switch p.Name {
		case "claude":
			kind, url = "anthropic", ""
		case "admin":
			url += "/admin"
		}
		return egress.Upstream{Type: kind, URL: url, Transport: func() (http.RoundTripper, error) { return upstream(p.Name), nil }}, nil
	}
	endpoints := []endpoint.Policy{
		{Name: "api", Connection: "connection://api", Placeholder: "api-placeholder"},
		{Name: "admin", Connection: "connection://admin", Placeholder: "adm-placeholder"},
		{Name: "claude", Connection: "connection://claude", Placeholder: "ant-placeholder"},
	}
	rule := func(name string, transform *policy.Transform, actions ...string) policy.EgressPolicy {
		p := policy.EgressPolicy{Spec: policy.Spec{
			Principals: []policy.Principal{{Subject: "coder"}}, Rules: []policy.Rule{{Endpoints: []string{"api"}, Actions: actions}}, Transform: transform,
		}}
		p.Name = name
		return p
	}
	decide := func(caller *identity.Caller, r *http.Request, policies ...policy.EgressPolicy) egress.Decision {
		GinkgoHelper()
		sent = nil
		d, err := egress.New(connect, endpoints, policies, evaluate)
		Expect(err).NotTo(HaveOccurred())
		return d.Decide(caller, r)
	}
	call := func(path, body string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "https://api.example.com"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer api-placeholder")
		return r
	}
	pass := func(d egress.Decision) string {
		GinkgoHelper()
		Expect(d.Status).To(BeZero(), d.Reason)
		response, err := d.Via(upstream("the proxy")).RoundTrip(d.Upstream)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = response.Body.Close() }()
		text, err := io.ReadAll(response.Body)
		Expect(err).NotTo(HaveOccurred())
		return string(text)
	}
	// It would let an expression see or leak a credential.
	blind := `request.toJSON().contains("placeholder") ? test.Fail(["seen"]) : `

	It("are decided on, sent with the credential, and answered", func() {
		r := call("/v1/old", `{"a":1}`)
		d := decide(coder, r, rule("p", &policy.Transform{
			Request:  blind + `request.merge({"path": "/v1/new", "body": request.body.merge({"team": caller.subject + endpoint})})`,
			Response: `response.merge({"body": response.body.omit(["key"])})`,
		}, "v1/new:write"))
		Expect(pass(d)).To(MatchJSON(`{"ok":true}`))
		Expect(sent.URL.Path).To(Equal("/v1/new"))
		Expect(sent.Header.Get("Authorization")).To(Equal("Bearer api"))
		body, _ := io.ReadAll(sent.Body)
		Expect(body).To(MatchJSON(`{"a":1,"team":"coderapi"}`))
		Expect(d.Reason).To(Equal("/v1/new:POST permitted by p#0; authenticated by connection://api; changed by policy p"))
		Expect(r.URL.Path).To(Equal("/v1/old"))
		Expect(r.Header.Get("Authorization")).To(Equal("Bearer api-placeholder"))
	})

	It("cannot reach what the policy does not permit", func() {
		d := decide(coder, call("/v1/old", `{}`), rule("p", &policy.Transform{Request: `request.merge({"path": "/v1/new"})`}, "v1/old:write"))
		Expect(d.Status).To(Equal(403))
		Expect(d.Reason).To(ContainSubstring("/v1/new:POST is not permitted"))
	})

	It("cannot take a request to another endpoint", func() {
		d := decide(coder, call("/v1/old", `{}`), rule("p", &policy.Transform{Request: `request.merge({"path": "/admin/x"})`}, "**:*"))
		Expect(d.Status).To(Equal(403))
		Expect(d.Reason).To(ContainSubstring("past the endpoint"))
	})

	It("cannot make a path that a server could read as another", func() {
		d := decide(coder, call("/v1/old", `{}`), rule("p", &policy.Transform{Request: `request.merge({"path": "/v1/../v2"})`}, "**:*"))
		Expect(d.Status).To(Equal(403))
	})

	It("cannot hide a placeholder that is in the wrong place", func() {
		d := decide(coder, call("/v1/a", `{"leak":"api-placeholder"}`), rule("p", &policy.Transform{Request: `request.merge({"body": {}})`}, "**:*"))
		Expect(d.Status).To(Equal(403))
		Expect(d.Reason).To(ContainSubstring("exfiltration"))
	})

	It("are those of every policy for the caller and the endpoint, by name, whichever permits", func() {
		wrap := func(text string) *policy.Transform {
			return &policy.Transform{
				Request:  `request.merge({"body": {"by": request.body.by + "` + text + `"}})`,
				Response: `response.merge({"body": response.body.merge({"by": response.body.?by.orValue("") + "` + text + `"})})`,
			}
		}
		other, elsewhere := rule("c", wrap("c"), "**:*"), rule("d", wrap("d"), "**:*")
		other.Spec.Principals[0].Subject = "someone"
		elsewhere.Spec.Rules[0].Endpoints = []string{"admin"}
		d := decide(coder, call("/v1/a", `{"by":""}`), rule("b", wrap("b"), "nothing:read"), rule("a", wrap("a"), "nothing:read"), other, elsewhere, rule("e", nil, "**:*"))
		Expect(pass(d)).To(MatchJSON(`{"key":"k","ok":true,"by":"ba"}`))
		body, _ := io.ReadAll(sent.Body)
		Expect(body).To(MatchJSON(`{"by":"ab"}`))
		Expect(d.Reason).To(HaveSuffix("changed by policy a and policy b"))
	})

	It("decide which model a call is for", func() {
		r := httptest.NewRequest(http.MethodPost, "https://api.anthropic.com/v1/messages", strings.NewReader(`{"model":"claude-opus-5"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Api-Key", "ant-placeholder")
		p := rule("p", &policy.Transform{Request: blind + `request.merge({"body": request.body.merge({"model": "claude-haiku-5"})})`}, "model/claude-haiku-*:call")
		p.Spec.Rules[0].Endpoints = []string{"claude"}
		d := decide(coder, r, p)
		Expect(d.Status).To(BeZero(), d.Reason)
		Expect(d.Reason).To(ContainSubstring("model/claude-haiku-5:call permitted"))
	})

	It("change what is sent with the client's own credential", func() {
		r := call("/v1/a", `{}`)
		r.Header.Set("Authorization", "Bearer its-own")
		d := decide(coder, r, rule("p", &policy.Transform{Response: `response.merge({"status": 201})`}, "**:*"))
		Expect(pass(d)).To(MatchJSON(`{"key":"k","ok":true}`))
		Expect(sent.Header.Get("Authorization")).To(Equal("Bearer the proxy"))
	})

	It("refuse what they fail on, and tell the operator alone why", func() {
		d := decide(coder, call("/v1/a", `{}`), rule("p", &policy.Transform{Request: `test.Fail(["the reason"])`}, "**:*"))
		Expect(d.Status).To(Equal(403))
		Expect(d.Reason).To(Equal("policy p does not let this request through"))
		Expect(d.Cause).To(MatchError(ContainSubstring("the request transform of policy p")))
	})

	It("do nothing for a caller that no policy is for", func() {
		d := decide(nil, call("/v1/a", `{}`), rule("p", &policy.Transform{Request: `test.Fail(["seen"])`}, "**:*"))
		Expect(d.Reason).To(ContainSubstring("default deny"))
	})

	It("need something that evaluates them", func() {
		_, err := egress.New(connect, endpoints, []policy.EgressPolicy{rule("p", &policy.Transform{Request: "request"}, "**:*")}, nil)
		Expect(err).To(MatchError(ContainSubstring("nothing here can evaluate")))
	})
})
