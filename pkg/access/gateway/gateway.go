// Package gateway opens the roles whose secret must not reach whoever has them. It
// trusts the access broker's passes, holds each request to the role and to every
// level of rules, and then sends it with a credential of its own.
package gateway

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/flanksource/telltale/internal/callers"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Options are what a gateway is made of.
type Options struct {
	// Policies must be those of the broker, which have been validated.
	Policies []access.AccessPolicy
	// Deployment are Cedar rules above those of every policy, if any.
	Deployment *cedar.Policies
	// Verify checks a token that the broker signed for this gateway. Its error must be
	// a callers.ErrOutage where it could not find out, as that of
	// callers.Environment.Workload is: any other says that the token is not good.
	Verify func(ctx context.Context, raw string) (*identity.Caller, error)
	// Upstreams send what is allowed.
	Upstreams Upstreams
	// Transform evaluates CEL. Without it, no policy may have transforms on requests.
	Transform func(ctx context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error)
	Log       func(entry any)
}

// Entry is one line of the log. It never holds a token or a body.
type Entry struct {
	Event  string   `json:"event"`
	Issuer string   `json:"issuer,omitempty"`
	Sub    string   `json:"sub,omitempty"`
	Role   string   `json:"role,omitempty"`
	Method string   `json:"method"`
	Path   string   `json:"path"`
	Allow  bool     `json:"allow"`
	Rules  []string `json:"rules,omitempty"`
	Reason string   `json:"reason,omitempty"`
	Status int      `json:"status,omitempty"`
}

// Gateway answers for the roles that can be had by remote-proxy.
type Gateway struct{ Options }

// opened is one role as the gateway serves it.
type opened struct {
	policy   *access.AccessPolicy
	role     *access.Role
	kind     string
	upstream credential.Upstream
}

// New is a gateway whose policies Check has yet to look at.
func New(options Options) (*Gateway, error) {
	if options.Verify == nil || options.Upstreams == nil || options.Log == nil {
		return nil, errors.New("an access gateway needs a verifier, upstreams and a log")
	}
	return &Gateway{options}, nil
}

// Served is whether the gateway can open a role that is for it.
type Served struct {
	Role, Policy string
	// Err is why it cannot, and holds no secret.
	Err error
}

// Roles are all that this gateway is to open. It compiles the rules of each, which is
// too much to do for each request.
func (g *Gateway) Roles() []Served {
	var roles []Served
	for i := range g.Policies {
		for j := range g.Policies[i].Spec.Roles {
			to, err := open(&g.Policies[i], &g.Policies[i].Spec.Roles[j])
			if to == nil && err == nil {
				continue
			}
			if err == nil {
				err = g.usable(to)
			}
			roles = append(roles, Served{Role: g.Policies[i].Spec.Roles[j].Name, Policy: g.Policies[i].Name, Err: err})
		}
	}
	return roles
}

// Check refuses policies with a role that this gateway is to open and cannot.
func (g *Gateway) Check() error {
	var errs []error
	for _, role := range g.Roles() {
		if role.Err != nil {
			errs = append(errs, fmt.Errorf("role %s: %w", role.Role, role.Err))
		}
	}
	return errors.Join(errs...)
}

// open is a role that a gateway serves, or nil for one that it does not.
func open(policy *access.AccessPolicy, role *access.Role) (*opened, error) {
	kind, target, err := role.Chosen()
	if err != nil {
		return nil, err
	}
	gated, is := target.(credential.Gated)
	if !is || !role.Gives(credential.RemoteProxy) {
		return nil, nil
	}
	return &opened{policy: policy, role: role, kind: kind, upstream: gated.Upstream()}, nil
}

func (g *Gateway) usable(to *opened) error {
	if to.transforms() && g.Transform == nil {
		return errors.New("it has transforms, which this gateway is not set up for")
	}
	_, err := g.handler(to, &identity.Caller{Provider: "none", Subject: "none"})
	return err
}

// find is the role of a name, or nil.
func (g *Gateway) find(name string) (*opened, error) {
	for i := range g.Policies {
		roles := g.Policies[i].Spec.Roles
		if at := slices.IndexFunc(roles, func(role access.Role) bool { return role.Name == name }); at >= 0 {
			return open(&g.Policies[i], &roles[at])
		}
	}
	return nil, nil
}

// handler serves one role to one caller, at the paths under the role's name. Its error
// is a closed where nothing can send the role's requests.
func (g *Gateway) handler(to *opened, caller *identity.Caller) (http.Handler, error) {
	target, err := to.target()
	if err != nil {
		return nil, err
	}
	upstream, err := g.Upstreams.Upstream(target)
	if err != nil {
		return nil, closed{err}
	}
	rules, err := g.rules(to)
	if err != nil {
		return nil, err
	}
	switch to.upstream.Engine {
	case credential.HTTP:
		return g.http(to, target.Address, caller, rules, &sending{to: upstream})
	case credential.MCP:
		return g.mcp(to, caller, rules, &sending{to: upstream})
	case credential.Cloudflare:
		return g.cloudflare(to, caller, rules, &sending{to: upstream, refuses: true})
	}
	return nil, fmt.Errorf("there is no gateway for %s", to.kind)
}

// rules are the limits of the role, within every level of rules on requests.
func (g *Gateway) rules(to *opened) (*cedar.Policies, error) {
	scope := "action"
	if actions := to.upstream.Actions; len(actions) > 0 {
		names := make([]string, len(actions))
		for i, action := range actions {
			names[i] = "Action::" + cedar.Quote(action)
		}
		if to.upstream.Engine == credential.MCP {
			names = append(names, `Action::"mcp:connect"`)
		}
		scope = "action in [" + strings.Join(names, ", ") + "]"
	}
	limits, err := cedar.Load("limits", []byte(`@id("telltale/limits") permit (principal, `+scope+`, resource);`))
	if err != nil {
		return nil, err
	}
	levels, err := to.policy.OnRequests(g.Deployment, to.role)
	if err != nil {
		return nil, err
	}
	return limits.Within(levels...), nil
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	entry := Entry{Event: "access-gateway", Method: r.Method, Path: r.URL.Path}
	handler, name, status, err := g.admit(r, &entry)
	if err != nil {
		g.refuse(w, r, entry, status, err)
		return
	}
	inner := r.Clone(r.Context())
	if name != "" {
		inner.URL.Path, inner.URL.RawPath = strings.TrimPrefix(r.URL.Path, "/"+name), strings.TrimPrefix(r.URL.EscapedPath(), "/"+name)
	}
	for _, secret := range keys {
		inner.Header.Del(secret)
	}
	handler.ServeHTTP(w, inner)
}

// admit finds what serves a request, and refuses one without a pass for its role.
// name is empty where the handler wants it left in the path.
func (g *Gateway) admit(r *http.Request, entry *Entry) (handler http.Handler, name string, status int, err error) {
	// A page that got hold of a token must not be able to use it here.
	if r.Header.Get("Origin") != "" {
		return nil, "", http.StatusForbidden, errors.New("requests from web pages are not accepted")
	}
	verified, err := g.Verify(r.Context(), token(r))
	if errors.Is(err, callers.ErrOutage) {
		return nil, "", http.StatusServiceUnavailable, fmt.Errorf("read the broker's keys: %w", err)
	}
	if err != nil {
		return nil, "", http.StatusUnauthorized, fmt.Errorf("the token was not accepted: %w", err)
	}
	pass, caller, err := access.ReadPass(verified)
	if err != nil {
		return nil, "", http.StatusUnauthorized, err
	}
	entry.Issuer, entry.Sub, entry.Role = caller.Provider, caller.Subject, pass.Role
	if asked, _, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/"); asked != pass.Role {
		return nil, "", http.StatusForbidden, fmt.Errorf("the token is for the role %s, whose address starts with /%s/", pass.Role, pass.Role)
	}
	to, err := g.find(pass.Role)
	if err != nil {
		return nil, "", http.StatusInternalServerError, err
	}
	if to == nil {
		return nil, "", http.StatusForbidden, fmt.Errorf("this gateway does not open the role %s", pass.Role)
	}
	if digest, err := to.role.Digest(); err != nil || digest != pass.Digest {
		return nil, "", http.StatusForbidden, errors.Join(fmt.Errorf("the role %s is another here than the broker granted: ask for it again, or wait until both have the same policies", pass.Role), err)
	}
	if err := sameRules(to, pass); err != nil {
		return nil, "", http.StatusForbidden, err
	}
	if handler, err = g.handler(to, caller); err != nil {
		if _, is := errors.AsType[closed](err); is {
			return nil, "", http.StatusServiceUnavailable, fmt.Errorf("this gateway cannot open the role %s now: %w", pass.Role, err)
		}
		return nil, "", http.StatusInternalServerError, err
	}
	if to.upstream.Engine == credential.MCP {
		return handler, "", 0, nil
	}
	return handler, pass.Role, 0, nil
}

// closed is why nothing can send a role's requests, which callers are told.
type closed struct{ error }

var errRulesChanged = errors.New("get a new one, or wait until both have the same policies")

// sameRules refuses a pass that was given by other rules than this gateway's: one of
// the two has a change that the other lacks.
func sameRules(to *opened, pass *access.Pass) error {
	if pass.Rules == "" {
		return errors.New("the token does not say which rules it was given by, since the broker is older than this gateway: upgrade the broker first")
	}
	rules, err := to.policy.RulesDigest(to.role)
	if err != nil {
		return err
	}
	if rules != pass.Rules {
		return fmt.Errorf("the role %s has other rules here than at the broker when it gave the token: %w", pass.Role, errRulesChanged)
	}
	return nil
}

// token is what a request brings, as each service's tools send their keys.
func token(r *http.Request) string {
	scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if strings.EqualFold(scheme, "Bearer") && value != "" {
		return value
	}
	return r.Header.Get("X-Api-Key")
}

func (g *Gateway) refuse(w http.ResponseWriter, r *http.Request, entry Entry, status int, err error) {
	entry.Status, entry.Reason = status, err.Error()
	g.Log(entry)
	told := credential.Refusal{Message: err.Error()}
	switch {
	case errors.Is(err, errRulesChanged):
		told.Code = credential.RulesChanged
	case status == http.StatusInternalServerError:
		told.Message = "the gateway failed; see its log"
	case errors.Is(err, callers.ErrOutage):
		told.Message = "the gateway cannot check the token now: try again"
	case status == http.StatusUnauthorized:
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	drain(r.Body)
	answer(w, status, told)
}

func answer(w http.ResponseWriter, status int, told credential.Refusal) {
	told.Message = "telltale access gateway: " + told.Message
	told.Write(w, status)
}
