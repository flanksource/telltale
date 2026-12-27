// Package mcp is a gateway to MCP servers over Streamable HTTP. A caller sends
// its workload identity token, or the one a person's app got when they signed
// in, and gets what Cedar policies allow done with a credential of the server's
// that it never sees. A server is there for as long
// as an EgressPolicy with its name is.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	cedargo "github.com/cedar-policy/cedar-go"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

// Header is a credential as the request header it travels in, as commons-db's
// connection/inject has it.
type Header struct {
	// Origin is scheme://host[:port], the only place the credential may go.
	Origin string
	// Name and Prefix are the header and what precedes Value in it, such as
	// Authorization and "Bearer ".
	Name, Prefix, Value string
	// ExpiresAt is when Value stops working; zero when it does not.
	ExpiresAt time.Time
}

// Options are what a gateway is made of.
type Options struct {
	// Find is the EgressPolicy of a name, or nil without one. It is asked for
	// each request, so a policy counts from the moment it is there.
	Find func(ctx context.Context, name string) (*policy.EgressPolicy, error)
	// Server is one that no EgressPolicy describes, or nil without one of that name.
	// Where it is set, Find and Policies are not used.
	Server func(ctx context.Context, name string) (*Server, error)
	// Policies are the deployment's own rules, for every server. A server's
	// policy adds to them, and cannot permit what they forbid.
	Policies *cedar.Policies
	// Credential is one that a policy names. It is asked for each request that
	// is permitted: whoever supplies it keeps it for as long as it lasts.
	Credential func(ctx context.Context, name string) (Header, error)
	// Verify checks a caller's token for one server.
	Verify func(ctx context.Context, raw, server string) (*identity.Caller, error)
	// Challenge is the WWW-Authenticate header for a server that people sign in
	// to. Without one, it is a plain "Bearer".
	Challenge func(server string) string
	// Transform evaluates a CEL expression of a policy, as transform.Evaluate
	// does. Without one, a server whose policy has transforms is closed.
	Transform func(ctx context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error)
	// Transport reaches the servers. It must not follow redirects.
	Transport http.RoundTripper
	Log       func(Entry)
}

// Server is what a gateway needs of one. Its tools are the actions mcp:<tool>.
type Server struct {
	URL        string
	Credential string
	Policies   *cedar.Policies
	Transform  policy.Transform
}

// Entry is one line of the log: a decision, and then its result. It never
// holds a token, a tool's arguments or an answer. Asked is the tool a caller
// named, when a transform made it another.
type Entry struct {
	Event  string            `json:"event"`
	Caller map[string]string `json:"caller,omitempty"`
	Server string            `json:"server,omitempty"`
	Method string            `json:"method,omitempty"`
	Tool   string            `json:"tool,omitempty"`
	Asked  string            `json:"asked,omitempty"`
	Allow  bool              `json:"allow"`
	Rules  []string          `json:"rules,omitempty"`
	Reason string            `json:"reason,omitempty"`
	Status int               `json:"status,omitempty"`
}

// Gateway answers for the servers.
type Gateway struct{ Options }

// upstream is the server a request is for.
type upstream struct {
	name string
	// actions is what comes before the name of a tool in its action.
	actions    string
	url        *url.URL
	credential string
	policies   *cedar.Policies
	transform  policy.Transform
	caller     *identity.Caller
}

// New is a gateway to the servers of the policies it finds.
func New(options Options) (*Gateway, error) {
	if options.Server == nil && (options.Find == nil || options.Policies == nil) || options.Credential == nil || options.Verify == nil || options.Transport == nil || options.Log == nil {
		return nil, errors.New("an MCP gateway needs a way to find policies and credentials, policies of its own, a verifier, a transport and a log")
	}
	return &Gateway{options}, nil
}

// find is the server called name. A policy that does not hold up closes its
// server, and no other.
func (g *Gateway) find(ctx context.Context, name string) (upstream, error) {
	broken := func(err error) error {
		return &failure{refusal: refuse(http.StatusInternalServerError, codeInvalid, "the policy of %s cannot be used; see the gateway's log", name), cause: fmt.Sprintf("the policy of %s: %s", name, err)}
	}
	if g.Server != nil {
		found, err := g.Server(ctx, name)
		if err != nil {
			return upstream{}, broken(err)
		}
		if found == nil {
			return upstream{}, errNoServer
		}
		to, err := url.Parse(found.URL)
		if err != nil {
			return upstream{}, broken(err)
		}
		if found.Transform != (policy.Transform{}) && g.Transform == nil {
			return upstream{}, broken(errors.New("it has transforms, which this gateway is not set up for"))
		}
		return upstream{name: name, actions: "mcp:", url: to, credential: found.Credential, policies: found.Policies, transform: found.Transform}, nil
	}
	found, err := g.Find(ctx, name)
	if err != nil {
		return upstream{}, broken(err)
	}
	if found == nil || found.Spec.MCP == nil {
		return upstream{}, errNoServer
	}
	if err := found.Validate(); err != nil {
		return upstream{}, broken(err)
	}
	if found.Name != name {
		return upstream{}, broken(fmt.Errorf("it is called %q", found.Name))
	}
	own, err := found.CedarPolicies()
	if err != nil {
		return upstream{}, broken(err)
	}
	policies, err := g.Policies.With(name+"/", own)
	if err != nil {
		return upstream{}, broken(err)
	}
	to, err := url.Parse(found.Spec.MCP.URL)
	if err != nil {
		return upstream{}, broken(err)
	}
	server := upstream{name: name, actions: name + "/", url: to, credential: found.Spec.MCP.Credential, policies: policies}
	if found.Spec.Transform != nil {
		if server.transform = *found.Spec.Transform; g.Transform == nil {
			return upstream{}, broken(errors.New("it has transforms, which this gateway is not set up for"))
		}
	}
	return server, nil
}

// connect is the action of using a server at all. A tool of that name would be
// mcp:connect too where the actions of tools start with mcp:, so it is refused.
const connect = "mcp:connect"

var errNoServer = refuse(http.StatusNotFound, codeInvalid, "there is no MCP server at this address")

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	entry := Entry{Event: "decision"}
	to, m, err := g.judge(r, &entry)
	if err != nil {
		g.refuse(w, r, entry, m, err)
		return
	}
	entry.Allow = true
	g.Log(entry)
	g.send(w, r, entry, to, m)
}

// judge finds the server a request is for and the message it carries, and
// refuses whatever the policies do not permit.
func (g *Gateway) judge(r *http.Request, entry *Entry) (to upstream, m message, err error) {
	// A page that got hold of a token must not be able to use it here.
	if r.Header.Get("Origin") != "" {
		return to, m, refuse(http.StatusForbidden, codeInvalid, "requests from web pages are not accepted")
	}
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return to, m, refuse(http.StatusUnauthorized, codeInvalid, "send a workload identity token as a bearer token")
	}
	name, found := serverOf(r)
	caller, err := g.Verify(r.Context(), token, name)
	if err != nil {
		return to, m, refuse(http.StatusUnauthorized, codeInvalid, "the token was not accepted: %s", err)
	}
	entry.Caller = map[string]string{"issuer": caller.Provider, "sub": caller.Subject}
	if caller.Client != "" {
		entry.Caller["client"] = caller.Client
	}
	if !found || r.URL.RawQuery != "" {
		return to, m, errNoServer
	}
	entry.Server = name
	switch {
	case r.Method == http.MethodPost:
		if m, err = readMessage(r); err != nil {
			return to, m, err
		}
	case r.Method != http.MethodDelete || r.Header.Get("Mcp-Session-Id") == "":
		// No stream outside a request: a client must do without one anyway.
		return to, m, refuse(http.StatusMethodNotAllowed, codeInvalid, "send messages with POST, and end a session with DELETE")
	}
	entry.Method, entry.Tool = fmt.Sprintf("%.64s", m.method), m.tool
	if to, err = g.find(r.Context(), name); err != nil {
		return to, m, err
	}
	to.caller = caller
	policies := to.asks(entry)
	if !policies.permit(connect) {
		return to, m, refuse(http.StatusForbidden, codeForbidden, "no policy permits this caller to use %s", to.name)
	}
	if err := m.known(); err != nil {
		return to, m, err
	}
	// Policies decide on what a transform makes of a call, which is what is sent.
	asked := m.tool
	if m, err = g.transformRequest(r.Context(), to, m); err != nil {
		return to, m, err
	}
	if entry.Tool = m.tool; asked != m.tool {
		entry.Asked = asked
	}
	if m.method == callTool && to.actions+m.tool == connect {
		return to, m, refuse(http.StatusOK, codeForbidden, "no policy can be about a tool called %s", m.tool)
	}
	if m.method == callTool && !policies.permit(to.actions+m.tool) {
		// With 200, so that a client shows its model the reason: many take any
		// other status for a broken connection.
		return to, m, refuse(http.StatusOK, codeForbidden, "no policy permits this caller to call %s", m.tool)
	}
	return to, m, nil
}

// serverOf is the name in the address of a request, /<name>/mcp.
func serverOf(r *http.Request) (name string, found bool) {
	name, found = strings.CutSuffix(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/mcp")
	if !found || !policy.ValidMCPName(name) {
		return "", false
	}
	return name, true
}

// Has reports whether there is a server called name.
func (g *Gateway) Has(ctx context.Context, name string) (bool, error) {
	if !policy.ValidMCPName(name) {
		return false, nil
	}
	_, err := g.find(ctx, name)
	if errors.Is(err, errNoServer) {
		return false, nil
	}
	return err == nil, cause(err)
}

// Permits reports whether the policies let caller use a server at all, so that
// a person who may not learns it as they sign in.
func (g *Gateway) Permits(ctx context.Context, caller *identity.Caller, name string) (bool, error) {
	if !policy.ValidMCPName(name) {
		return false, nil
	}
	to, err := g.find(ctx, name)
	if errors.Is(err, errNoServer) {
		return false, nil
	}
	if err != nil {
		return false, cause(err)
	}
	to.caller = caller
	return to.asks(&Entry{}).permit(connect), nil
}

// cause is what the log has of an error, in place of what a caller is told.
func cause(err error) error {
	var failed *failure
	if errors.As(err, &failed) {
		return errors.New(failed.cause)
	}
	return err
}

// asking puts one caller's actions on one server to its policies.
type asking struct {
	to        upstream
	entry     *Entry
	principal cedargo.EntityUID
	entities  cedargo.EntityMap
	context   cedargo.Record
}

func (u upstream) asks(entry *Entry) asking {
	who, entities := principal.Of(u.caller)
	at := cedargo.NewEntityUID("Server", cedargo.String(u.name))
	entities[at] = cedargo.Entity{UID: at}
	context := cedargo.RecordMap{}
	if u.caller.Client != "" {
		context["client"] = cedargo.String(u.caller.Client)
	}
	return asking{to: u, entry: entry, principal: who, entities: entities, context: cedargo.NewRecord(context)}
}

// permit asks whether the caller may do action. Each tool is an action of its
// own, in a group with the server's name and in "call", as calls of any target
// are: a rule on a group permits also the tools a server adds later, and one
// that names tools does not. The log names
// the rules that refused, or all that together permitted.
func (a asking) permit(action string) bool {
	uid := cedargo.NewEntityUID("Action", cedargo.String(action))
	if action != connect {
		a.entities[uid] = cedargo.Entity{UID: uid, Parents: cedargo.NewEntityUIDSet(cedargo.NewEntityUID("Action", cedargo.String(a.to.name)), cedargo.NewEntityUID("Action", endpoint.Call))}
	}
	decision := a.to.policies.Decide(a.entities, cedargo.Request{Principal: a.principal, Action: uid, Resource: cedargo.NewEntityUID("Server", cedargo.String(a.to.name)), Context: a.context})
	if !decision.Allow {
		a.entry.Rules = nil
	}
	a.entry.Rules = append(a.entry.Rules, decision.Rules...)
	slices.Sort(a.entry.Rules)
	a.entry.Rules = slices.Compact(a.entry.Rules)
	return decision.Allow
}

// What passes from a caller to a server, beside Mcp-Param-, and back. The
// caller's token and cookies are among what does not.
var (
	sentOn   = []string{"Accept", "Content-Type", "Mcp-Protocol-Version", "Mcp-Session-Id", "Mcp-Method", "Mcp-Name"}
	sentBack = []string{"Content-Type", "Cache-Control", "Mcp-Protocol-Version", "Mcp-Session-Id", "Retry-After", "X-Accel-Buffering"}
)

const mirroredParam = "Mcp-Param-"

func (g *Gateway) send(w http.ResponseWriter, r *http.Request, entry Entry, to upstream, m message) {
	entry.Event = "result"
	fail := func(reason, told string) {
		g.refuse(w, r, entry, m, &failure{refusal: refuse(http.StatusBadGateway, codeInvalid, "%s", told), cause: reason})
	}
	credential, err := g.authenticate(r.Context(), to)
	if err != nil {
		fail("not sent: the credential of "+to.name+": "+err.Error(), "the request was allowed, but the gateway has no working credential for "+to.name+", so nothing was sent")
		return
	}
	request, err := http.NewRequestWithContext(r.Context(), r.Method, to.url.String(), bytes.NewReader(m.raw))
	if err != nil {
		fail("not sent: "+err.Error(), "the request was allowed, but the gateway could not send it")
		return
	}
	for name, values := range r.Header {
		if slices.Contains(sentOn, name) || strings.HasPrefix(name, mirroredParam) {
			request.Header[name] = values
		}
	}
	if entry.Asked != "" && request.Header.Get("Mcp-Name") != "" {
		request.Header.Set("Mcp-Name", encodeHeader(m.tool))
	}
	request.Header.Set("User-Agent", "telltale")
	if credential.Name != "" {
		request.Header.Set(credential.Name, credential.Prefix+credential.Value)
	}
	response, err := g.Transport.RoundTrip(request)
	if err != nil {
		fail("outcome unknown: "+err.Error(), "the request was allowed, but it failed, so "+to.name+" may or may not have done it")
		return
	}
	defer func() { _ = response.Body.Close() }()
	entry.Status = response.StatusCode
	switch status := response.StatusCode; {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		// Passed on, it would have the caller sign in again, which cannot help.
		fail(fmt.Sprintf("%s refused the gateway's credential with %d", to.name, status), to.name+" refused the gateway's own credential")
		return
	case status >= 300 && status < 400:
		fail(fmt.Sprintf("%s redirects with %d, which is not followed", to.name, status), to.name+" is not at the address the gateway has")
		return
	}
	kind, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	change := g.changes(r.Context(), to, m)
	if response.StatusCode >= 300 {
		change = nil // a refusal of the server's, which holds no result
	}
	var changed []byte
	switch {
	case change == nil:
	case kind == "application/json":
		if changed, err = change.all(response.Body); err != nil {
			fail("done, but the answer was not passed on: "+err.Error(), to.name+" answered, but the gateway could not change its answer as the policy says")
			return
		}
	case kind != "text/event-stream":
		fail(fmt.Sprintf("done, but the answer is %.64q, which cannot be transformed", kind), to.name+" answered, but the gateway could not change its answer as the policy says")
		return
	}
	g.Log(entry)
	for _, name := range sentBack {
		if values := response.Header.Values(name); len(values) > 0 {
			w.Header()[name] = values
		}
	}
	w.WriteHeader(response.StatusCode)
	switch {
	case changed != nil:
		_, _ = w.Write(changed)
	case change != nil:
		if err := change.events(w, response.Body); err != nil {
			entry.Reason = "the answer was cut short: " + err.Error()
			g.Log(entry)
		}
	default:
		Relay(w, response.Body)
	}
}

// authenticate is the credential a server's policy names, or none without one.
// It goes only where whoever supplied it said, whatever address a policy has.
func (g *Gateway) authenticate(ctx context.Context, to upstream) (Header, error) {
	if to.credential == "" {
		return Header{}, nil
	}
	credential, err := g.Credential(ctx, to.credential)
	switch {
	case err != nil:
		return Header{}, err
	case credential.Name == "" || credential.Value == "":
		return Header{}, errors.New("it is empty")
	case !strings.EqualFold(credential.Origin, to.url.Scheme+"://"+to.url.Host):
		return Header{}, fmt.Errorf("it is for %s, and not for %s", credential.Origin, to.url.Host)
	case !credential.ExpiresAt.IsZero() && !time.Now().Before(credential.ExpiresAt):
		return Header{}, fmt.Errorf("it expired at %s", credential.ExpiresAt.Format(time.RFC3339))
	}
	return credential, nil
}

// failure is a refusal whose cause is for the log alone.
type failure struct {
	*refusal
	cause string
}

func (f *failure) Unwrap() error { return f.refusal }

// refuse answers with a JSON-RPC error, so that a client can say why.
func (g *Gateway) refuse(w http.ResponseWriter, r *http.Request, entry Entry, m message, err error) {
	given := refuse(http.StatusInternalServerError, codeInvalid, "the gateway failed")
	errors.As(err, &given)
	status := given.status
	if status == http.StatusNotFound && given.code == codeMethod && r.Header.Get("Mcp-Protocol-Version") < perRequest {
		// Before that version, 404 meant that a session is over.
		status = http.StatusOK
	}
	entry.Reason = given.reason
	var failed *failure
	if errors.As(err, &failed) {
		entry.Reason = failed.cause
	}
	if entry.Status == 0 {
		entry.Status = status
	}
	g.Log(entry)
	switch status {
	case http.StatusUnauthorized:
		challenge := "Bearer"
		if name, found := serverOf(r); found && g.Challenge != nil {
			challenge = g.Challenge(name)
		}
		w.Header().Set("WWW-Authenticate", challenge)
	case http.StatusMethodNotAllowed:
		w.Header().Set("Allow", "POST, DELETE")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      jsontext.Value `json:"id,omitempty"`
		Error   rpcError       `json:"error"`
	}{"2.0", m.id, rpcError{given.code, "telltale: " + given.reason}})
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}
