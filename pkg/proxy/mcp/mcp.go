// Package mcp is a gateway to MCP servers over Streamable HTTP. A caller sends
// its workload identity token, and gets what Cedar policies allow done with a
// credential of the server's that it never sees. A server is there for as long
// as an EgressPolicy with its name is.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	cedargo "github.com/cedar-policy/cedar-go"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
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
	// Policies are the deployment's own rules, for every server. A server's
	// policy adds to them, and cannot permit what they forbid.
	Policies *cedar.Policies
	// Credential is one that a policy names. It is asked for each request that
	// is permitted: whoever supplies it keeps it for as long as it lasts.
	Credential func(ctx context.Context, name string) (Header, error)
	// Verify checks a caller's token.
	Verify func(raw string) (*identity.Caller, error)
	// Transport reaches the servers. It must not follow redirects.
	Transport http.RoundTripper
	Log       func(Entry)
}

// Entry is one line of the log: a decision, and then its result. It never
// holds a token, a tool's arguments or an answer.
type Entry struct {
	Event  string            `json:"event"`
	Caller map[string]string `json:"caller,omitempty"`
	Server string            `json:"server,omitempty"`
	Method string            `json:"method,omitempty"`
	Tool   string            `json:"tool,omitempty"`
	Allow  bool              `json:"allow"`
	Rules  []string          `json:"rules,omitempty"`
	Reason string            `json:"reason,omitempty"`
	Status int               `json:"status,omitempty"`
}

type gateway struct{ Options }

// upstream is the server a request is for.
type upstream struct {
	name       string
	url        *url.URL
	credential string
	policies   *cedar.Policies
}

// New is a gateway to the servers of the policies it finds.
func New(options Options) (http.Handler, error) {
	if options.Find == nil || options.Policies == nil || options.Credential == nil || options.Verify == nil || options.Transport == nil || options.Log == nil {
		return nil, errors.New("an MCP gateway needs a way to find policies and credentials, policies of its own, a verifier, a transport and a log")
	}
	return &gateway{options}, nil
}

// find is the server called name. A policy that does not hold up closes its
// server, and no other.
func (g *gateway) find(ctx context.Context, name string) (upstream, error) {
	broken := func(err error) error {
		return &failure{refusal: refuse(http.StatusInternalServerError, codeInvalid, "the policy of %s cannot be used; see the gateway's log", name), cause: fmt.Sprintf("the policy of %s: %s", name, err)}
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
	return upstream{name: name, url: to, credential: found.Spec.MCP.Credential, policies: policies}, nil
}

var errNoServer = refuse(http.StatusNotFound, codeInvalid, "there is no MCP server at this address")

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
func (g *gateway) judge(r *http.Request, entry *Entry) (to upstream, m message, err error) {
	// A page that got hold of a token must not be able to use it here.
	if r.Header.Get("Origin") != "" {
		return to, m, refuse(http.StatusForbidden, codeInvalid, "requests from web pages are not accepted")
	}
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return to, m, refuse(http.StatusUnauthorized, codeInvalid, "send a workload identity token as a bearer token")
	}
	caller, err := g.Verify(token)
	if err != nil {
		return to, m, refuse(http.StatusUnauthorized, codeInvalid, "the token was not accepted: %s", err)
	}
	entry.Caller = map[string]string{"issuer": caller.Provider, "sub": caller.Subject}

	name, found := strings.CutSuffix(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/mcp")
	if !found || !policy.ValidMCPName(name) || r.URL.RawQuery != "" {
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
	if err := permit(caller, to, m, entry); err != nil {
		return to, m, err
	}
	return to, m, m.known()
}

// permit asks the policies whether caller may use the server at all, and then
// the tool that a call names. Each tool is an action of its own, in a group
// with the server's name: a rule on the group permits also the tools a server
// adds later, and one that names tools does not.
func permit(caller *identity.Caller, to upstream, m message, entry *Entry) error {
	principal, entities := describe(caller)
	at := cedargo.NewEntityUID("Server", cedargo.String(to.name))
	connect := cedargo.NewEntityUID("Action", "mcp:connect")
	tool := cedargo.NewEntityUID("Action", cedargo.String(to.name+"/"+m.tool))
	entities[at] = cedargo.Entity{UID: at}
	entities[tool] = cedargo.Entity{UID: tool, Parents: cedargo.NewEntityUIDSet(cedargo.NewEntityUID("Action", cedargo.String(to.name)))}
	// The log names the rules that refused, or all that together permitted.
	decide := func(action cedargo.EntityUID) bool {
		decision := to.policies.Decide(entities, cedargo.Request{Principal: principal, Action: action, Resource: at})
		if !decision.Allow {
			entry.Rules = nil
		}
		entry.Rules = append(entry.Rules, decision.Rules...)
		slices.Sort(entry.Rules)
		entry.Rules = slices.Compact(entry.Rules)
		return decision.Allow
	}
	if !decide(connect) {
		return refuse(http.StatusForbidden, codeForbidden, "no policy permits this caller to use %s", to.name)
	}
	if m.method == callTool && !decide(tool) {
		// With 200, so that a client shows its model the reason: many take any
		// other status for a broken connection.
		return refuse(http.StatusOK, codeForbidden, "no policy permits this caller to call %s", m.tool)
	}
	return nil
}

// describe is a caller as policies see it: its issuer's name and its subject,
// and as tags every claim that is a string.
func describe(caller *identity.Caller) (cedargo.EntityUID, cedargo.EntityMap) {
	// Escaped, so no subject of one issuer can be taken for another's.
	uid := cedargo.NewEntityUID("Workload", cedargo.String(url.PathEscape(caller.Provider)+"/"+caller.Subject))
	claims := cedargo.RecordMap{}
	for name, value := range caller.Claims {
		if text, ok := value.(string); ok {
			claims[cedargo.String(name)] = cedargo.String(text)
		}
	}
	return uid, cedargo.EntityMap{uid: {
		UID: uid, Tags: cedargo.NewRecord(claims),
		Attributes: cedargo.NewRecord(cedargo.RecordMap{"issuer": cedargo.String(caller.Provider), "subject": cedargo.String(caller.Subject)}),
	}}
}

// What passes from a caller to a server, beside Mcp-Param-, and back. The
// caller's token and cookies are among what does not.
var (
	sentOn   = []string{"Accept", "Content-Type", "Mcp-Protocol-Version", "Mcp-Session-Id", "Mcp-Method", "Mcp-Name"}
	sentBack = []string{"Content-Type", "Cache-Control", "Mcp-Protocol-Version", "Mcp-Session-Id", "Retry-After", "X-Accel-Buffering"}
)

const mirroredParam = "Mcp-Param-"

func (g *gateway) send(w http.ResponseWriter, r *http.Request, entry Entry, to upstream, m message) {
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
	g.Log(entry)
	for _, name := range sentBack {
		if values := response.Header.Values(name); len(values) > 0 {
			w.Header()[name] = values
		}
	}
	w.WriteHeader(response.StatusCode)
	relay(w, response.Body)
}

// authenticate is the credential a server's policy names, or none without one.
// It goes only where whoever supplied it said, whatever address a policy has.
func (g *gateway) authenticate(ctx context.Context, to upstream) (Header, error) {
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
func (g *gateway) refuse(w http.ResponseWriter, r *http.Request, entry Entry, m message, err error) {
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
		w.Header().Set("WWW-Authenticate", "Bearer")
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
