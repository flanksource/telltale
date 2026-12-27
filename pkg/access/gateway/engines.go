package gateway

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	cloudflaregateway "github.com/flanksource/telltale/pkg/proxy/gateway"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/intercept"
	"github.com/flanksource/telltale/pkg/proxy/mcp"
	egresspolicy "github.com/flanksource/telltale/pkg/proxy/policy"
)

const (
	// maxBody is how long a request may be whose model has to be read. A Worker has
	// 128 MB for all that it does.
	maxBody = 16 << 20
	// maxDrained is how much of a refused body is taken in.
	maxDrained = 32 << 20
)

// transforms reports whether any changes the role's requests.
func (o *opened) transforms() bool {
	return onRequests(o.policy.Spec.Transform) || onRequests(o.role.Transform)
}

func onRequests(t *access.Transform) bool {
	return t != nil && (t.Tools != "" || t.Request != "" || t.Response != "")
}

// evaluate gives an expression the role beside what it gets from the proxy.
func (g *Gateway) evaluate(role *access.Role) func(context.Context, string, map[string]jsontext.Value) (jsontext.Value, error) {
	if g.Transform == nil {
		return nil
	}
	return func(ctx context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
		var err error
		if variables["role"], err = json.Marshal(map[string]any{"name": role.Name, "approval": role.Approval, "privileged": role.Privileged, "emergency": role.Emergency}); err != nil {
			return nil, err
		}
		return g.Transform(ctx, expression, variables)
	}
}

// credential is what the role's requests are sent with. It goes only where whoever
// supplied it said, whatever address a policy has.
func (g *Gateway) credential(ctx context.Context, to *opened, target *url.URL) (mcp.Header, error) {
	name := to.upstream.Credential
	header, err := g.Credential(ctx, name, to.kind)
	switch {
	case err != nil:
		return mcp.Header{}, fmt.Errorf("the credential %s: %w", name, err)
	case header.Name == "" || strings.TrimSpace(header.Value) == "":
		return mcp.Header{}, fmt.Errorf("the credential %s is empty", name)
	case !strings.EqualFold(header.Origin, target.Scheme+"://"+target.Host):
		return mcp.Header{}, fmt.Errorf("the credential %s is for %s, and not for %s", name, header.Origin, target.Host)
	}
	return header, nil
}

// authenticated adds the credential to what was allowed.
type authenticated struct {
	*Gateway
	to *opened
}

func (a authenticated) RoundTrip(r *http.Request) (*http.Response, error) {
	header, err := a.credential(r.Context(), a.to, r.URL)
	if err != nil {
		return nil, unsent{err}
	}
	r = r.Clone(r.Context())
	r.Header.Set(header.Name, header.Prefix+strings.TrimSpace(header.Value))
	return a.Transport.RoundTrip(r)
}

// unsent is a request that no upstream has seen.
type unsent struct{ error }

// http serves an API by its methods, paths and models.
func (g *Gateway) http(to *opened, caller *identity.Caller, rules *cedar.Policies) (http.Handler, error) {
	var changes []intercept.Interceptor
	for _, level := range []struct {
		name      string
		transform *access.Transform
	}{{"policy " + to.policy.Name, to.policy.Spec.Transform}, {"role " + to.role.Name, to.role.Transform}} {
		if t := level.transform; t != nil && (t.Request != "" || t.Response != "") {
			changes = append(changes, intercept.Interceptor{Name: level.name, Request: t.Request, Response: t.Response, Evaluate: g.evaluate(to.role)})
		}
	}
	var base *url.URL
	dispatcher, err := egress.New(func(endpoint.Policy) (egress.Upstream, error) {
		address := to.upstream.Address
		if address == "" {
			address = egress.Address(to.kind)
		}
		var err error
		if base, err = url.Parse(address); err != nil {
			return egress.Upstream{}, err
		}
		return egress.Upstream{Type: to.kind, URL: address, Policies: rules, Changes: changes,
			Transport: func() (http.RoundTripper, error) { return authenticated{g, to}, nil }}, nil
	}, []endpoint.Policy{{Name: to.role.Name, Connection: "connection://" + to.upstream.Credential, Match: to.upstream.Targets, Inject: endpoint.Inject{Mode: endpoint.InjectReplace}}}, nil, nil)
	if err != nil {
		return nil, err
	}
	dispatcher.MaxBody = maxBody
	return &api{Gateway: g, to: to, caller: caller, base: base, dispatcher: dispatcher}, nil
}

// api serves one role's requests to an HTTP API.
type api struct {
	*Gateway
	to         *opened
	caller     *identity.Caller
	base       *url.URL
	dispatcher *egress.Dispatcher
}

// kept are headers that say how a request came here, and not what it asks.
var kept = []string{"Connection", "Keep-Alive", "Te", "Trailer", "Transfer-Encoding", "Upgrade", "Forwarded", "Via"}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	entry := Entry{Event: "decision", Issuer: a.caller.Provider, Sub: a.caller.Subject, Role: a.to.role.Name, Method: r.Method, Path: r.URL.Path}
	prefix, raw := strings.TrimSuffix(a.base.Path, "/"), strings.TrimSuffix(a.base.EscapedPath(), "/")+r.URL.EscapedPath()
	r.URL.Scheme, r.URL.Host, r.Host, r.RequestURI = a.base.Scheme, a.base.Host, a.base.Host, ""
	r.URL.Path, r.URL.RawPath = prefix+r.URL.Path, raw
	for name := range r.Header {
		if slices.Contains(kept, name) || strings.HasPrefix(name, "Cf-") || strings.HasPrefix(name, "X-Forwarded-") || name == "X-Real-Ip" || name == "True-Client-Ip" {
			r.Header.Del(name)
		}
	}
	decision := a.dispatcher.Decide(a.caller, r)
	entry.Rules = decision.Rules
	if decision.Status == 0 && decision.Upstream == nil {
		decision.Status, decision.Reason = http.StatusForbidden, fmt.Sprintf("the role %s does not cover this request, or it is over %d MiB and its model cannot be read", a.to.role.Name, maxBody>>20)
	}
	if decision.Status != 0 {
		if entry.Reason = decision.Reason; decision.Cause != nil {
			entry.Reason = decision.Cause.Error()
		}
		entry.Status = decision.Status
		a.Log(entry)
		drain(r.Body)
		answer(w, decision.Status, decision.Reason)
		return
	}
	entry.Allow = true
	a.Log(entry)
	a.send(w, entry, decision)
}

func (a *api) send(w http.ResponseWriter, entry Entry, decision egress.Decision) {
	entry.Event = "result"
	response, err := decision.Via(nil).RoundTrip(decision.Upstream)
	if err != nil {
		told := "the request was allowed, but it failed, so it may or may not have been done"
		if _, not := errors.AsType[unsent](err); not {
			told = "the request was allowed, but the gateway has no working credential for it, so nothing was sent"
		} else if failure, changed := errors.AsType[*intercept.Failure](err); changed {
			told = failure.Reply()
		}
		entry.Status, entry.Reason = http.StatusBadGateway, err.Error()
		a.Log(entry)
		answer(w, entry.Status, told)
		return
	}
	defer func() { _ = response.Body.Close() }()
	entry.Status = response.StatusCode
	a.Log(entry)
	if response.StatusCode == http.StatusUnauthorized {
		// Passed on, it would have a tool sign in again, which cannot help.
		answer(w, http.StatusBadGateway, "the service refused the gateway's own credential")
		return
	}
	for name, values := range response.Header {
		// What is compressed may be so again on its way, to another length.
		if !slices.Contains(kept, name) && name != "Set-Cookie" && (name != "Content-Length" || response.Header.Get("Content-Encoding") == "") {
			w.Header()[name] = values
		}
	}
	w.WriteHeader(response.StatusCode)
	mcp.Relay(w, response.Body)
}

// one is the only transform there is of a policy and its role. These proxies run
// one, and leaving out the other would let pass what it is there to change.
func one(field, policy, role string) (string, error) {
	if policy != "" && role != "" {
		return "", fmt.Errorf("transform.%s: this gateway can run that of the policy or that of the role, and not both", field)
	}
	return policy + role, nil
}

func (o *opened) merged() (tools, request, response string, err error) {
	var policy, role access.Transform
	if o.policy.Spec.Transform != nil {
		policy = *o.policy.Spec.Transform
	}
	if o.role.Transform != nil {
		role = *o.role.Transform
	}
	var errs [3]error
	tools, errs[0] = one("tools", policy.Tools, role.Tools)
	request, errs[1] = one("request", policy.Request, role.Request)
	response, errs[2] = one("response", policy.Response, role.Response)
	return tools, request, response, errors.Join(errs[:]...)
}

// mcp serves the tools of one MCP server, at /<role>/mcp.
func (g *Gateway) mcp(to *opened, caller *identity.Caller, rules *cedar.Policies) (http.Handler, error) {
	if t := to.policy.Spec.Transform; t != nil && (t.Request != "" || t.Response != "") {
		// Those of a policy get an HTTP request, and an MCP server's its messages.
		return nil, errors.New("spec.transform.request and response cannot reach an MCP server through this gateway: put them on the role, or the role in another policy")
	}
	tools, request, response, err := to.merged()
	if err != nil {
		return nil, err
	}
	target, err := url.Parse(to.upstream.Address)
	if err != nil {
		return nil, err
	}
	served, err := mcp.New(mcp.Options{
		Server: func(context.Context, string) (*mcp.Server, error) {
			return &mcp.Server{URL: to.upstream.Address, Credential: to.upstream.Credential, Policies: rules, Transform: egresspolicy.Transform{Tools: tools, Request: request, Response: response}}, nil
		},
		Credential: func(ctx context.Context, _ string) (mcp.Header, error) { return g.credential(ctx, to, target) },
		Verify:     func(context.Context, string, string) (*identity.Caller, error) { return caller, nil },
		Transform:  g.evaluate(to.role), Transport: g.Transport, Log: func(entry mcp.Entry) { g.Log(entry) },
	})
	return verified{served}, err
}

// cloudflare serves one account of Cloudflare's.
func (g *Gateway) cloudflare(to *opened, caller *identity.Caller, rules *cedar.Policies) (http.Handler, error) {
	_, request, response, err := to.merged()
	if err != nil {
		return nil, err
	}
	var transform *egresspolicy.HTTPTransform
	if request != "" || response != "" {
		transform = &egresspolicy.HTTPTransform{Request: request, Response: response}
	}
	target, err := url.Parse(to.upstream.Address)
	if err != nil {
		return nil, err
	}
	served, err := cloudflaregateway.New(cloudflaregateway.Options{
		Account: to.upstream.Account, Policies: rules.Prefixed("cloudflare:"), Transform: transform, Evaluate: g.evaluate(to.role), Transport: g.Transport,
		Verify: func(string) (*identity.Caller, error) { return caller, nil },
		Token: func() (string, error) {
			header, err := g.credential(context.Background(), to, target)
			return header.Value, err
		},
		Log: func(entry cloudflaregateway.Entry) { g.Log(entry) },
	})
	if err != nil {
		return nil, err
	}
	return verified{served}, nil
}

// verified serves with a proxy that wants a token of its own, for a caller whose
// token has been checked and taken out.
type verified struct{ http.Handler }

func (v verified) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Header.Set("Authorization", "Bearer verified")
	v.Handler.ServeHTTP(w, r)
}

// drain takes in the rest of a refused body. Answered while still sending, a
// client may see a closed connection instead of the reason.
func drain(body io.Reader) {
	if body != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(body, maxDrained))
	}
}
