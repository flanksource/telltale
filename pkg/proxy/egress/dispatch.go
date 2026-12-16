package egress

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/commons-db/connection"
	"github.com/flanksource/commons-db/git"
	"github.com/flanksource/commons-db/models"

	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	egresspolicy "github.com/flanksource/telltale/pkg/proxy/policy"
)

// maxScannedBody bounds how much of a request body is scanned for a
// placeholder and decoded into an access.
const maxScannedBody = 1 << 20

// Connections hydrates the connection an endpoint names, its secrets
// resolved, and builds commons-db clients from it.
type Connections interface {
	connection.ConnectionContext
}

// Dispatcher is a proxy's endpoints, armed: each with its connection's
// address, placeholder and authenticating transport, and the EgressPolicies
// that say which callers may do what through them.
type Dispatcher struct {
	routes   []*route
	policies []egresspolicy.EgressPolicy
}

type route struct {
	policy      endpoint.Policy
	family      *family
	scheme      string
	hostport    string
	prefix      string
	placeholder string
	transport   http.RoundTripper
}

// New arms policies and the EgressPolicies that authorize them, hydrating
// each connection now so a missing one, or an action its type has no verb
// for, fails the start rather than a request.
func New(ctx Connections, policies []endpoint.Policy, egressPolicies []egresspolicy.EgressPolicy) (*Dispatcher, error) {
	if err := endpoint.ValidatePlaceholders(policies); err != nil {
		return nil, err
	}
	d := &Dispatcher{policies: egressPolicies}
	for _, policy := range policies {
		r, err := newRoute(ctx, policy)
		if err != nil {
			return nil, fmt.Errorf("endpoint %s: %w", policy.Name, err)
		}
		for _, other := range d.routes {
			if reason := overlapReason(other, r); reason != "" {
				return nil, fmt.Errorf("endpoints %s and %s route the same requests at equal precedence: %s", other.policy.Name, r.policy.Name, reason)
			}
		}
		d.routes = append(d.routes, r)
	}
	for _, pol := range egressPolicies {
		if err := d.validActions(pol); err != nil {
			return nil, fmt.Errorf("egress policy %s: %w", pol.Name, err)
		}
	}
	return d, nil
}

// validActions refuses an action an endpoint's connection type cannot
// decode. Endpoints the proxy does not have are left to the definition's
// static check: a policy may name another proxy's endpoints.
func (d *Dispatcher) validActions(pol egresspolicy.EgressPolicy) error {
	for _, rule := range pol.Spec.Rules {
		for _, r := range d.routes {
			if !rule.MatchesEndpoint(r.policy.Name) {
				continue
			}
			for _, action := range rule.Actions {
				_, verb, _ := endpoint.SplitAction(action)
				if err := validAction(r.family, verb); err != nil {
					return fmt.Errorf("endpoint %s action %s: %w", r.policy.Name, action, err)
				}
			}
		}
	}
	return nil
}

func newRoute(ctx Connections, policy endpoint.Policy) (*route, error) {
	if err := ValidateEndpoint(policy); err != nil {
		return nil, err
	}
	conn, err := ctx.HydrateConnectionByURL(policy.Connection)
	if err != nil {
		return nil, fmt.Errorf("connection %s: %w", policy.Connection, err)
	}
	if conn == nil {
		return nil, fmt.Errorf("connection %s not found", policy.Connection)
	}
	f, ok := families[conn.Type]
	if !ok {
		return nil, fmt.Errorf("connection %s is a %s connection; an http proxy endpoint routes to %s", policy.Connection, conn.Type, strings.Join(Types(), ", "))
	}
	raw := conn.URL
	if raw == "" {
		raw = f.defaultURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("connection %s has no http(s) url", policy.Connection)
	}
	if u.Scheme != "https" {
		return nil, fmt.Errorf("connection %s url %s is not https: credentials only travel over TLS", policy.Connection, u.Redacted())
	}
	r := &route{
		policy: policy, family: f, scheme: u.Scheme, hostport: withPort(u.Host, u.Scheme),
		prefix: strings.TrimSuffix(u.EscapedPath(), "/"), placeholder: policy.Placeholder,
	}
	if r.transport, err = newAuthTransport(ctx, *conn, f, policy.Scope); err != nil {
		return nil, fmt.Errorf("connection %s: %w", policy.Connection, err)
	}
	return r, nil
}

// ValidateEndpoint is what an http proxy refuses of an endpoint before any
// connection is read.
func ValidateEndpoint(policy endpoint.Policy) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	if err := policy.ValidatePlaceholder(); err != nil {
		return fmt.Errorf("endpoint %s: %w", policy.Name, err)
	}
	if !strings.HasPrefix(policy.Connection, "connection://") {
		return errors.New("connection is required: a connection://<name> reference")
	}
	return nil
}

// newAuthTransport builds the transport an authenticated request goes upstream
// through: an http connection's own commons-db client, or, for types
// commons-db has no client for yet, one that sets the credential header. A
// GitHub App connection sets a short-lived installation token limited to
// scope, minting one now so bad App credentials or scope fail the start.
func newAuthTransport(ctx Connections, conn models.Connection, f *family, scope *endpoint.Scope) (http.RoundTripper, error) {
	if conn.Type == models.ConnectionTypeGithub && conn.Properties["authType"] == "github-app" {
		var appScope git.GitHubAppTokenScope
		if scope != nil {
			appScope = git.GitHubAppTokenScope{Repositories: scope.Repositories, Permissions: scope.Permissions}
		}
		token, err := git.GitHubAppTokenSource(conn, appScope)
		if err != nil {
			return nil, err
		}
		if _, err := token(ctx); err != nil {
			return nil, err
		}
		base := baseTransport(conn)
		return roundTripper(func(r *http.Request) (*http.Response, error) {
			value, err := token(r.Context())
			if err != nil {
				return nil, err
			}
			r.Header.Set(f.header, f.scheme+" "+value)
			return base.RoundTrip(r)
		}), nil
	}
	if scope != nil {
		return nil, errors.New("scope needs a connection that mints scoped credentials: a github connection with properties.authType github-app")
	}
	if conn.Type == models.ConnectionTypeHTTP {
		client, err := connection.NewHTTPConnection(ctx, conn)
		if err != nil {
			return nil, err
		}
		return client.Transport(), nil
	}
	if conn.Password == "" {
		return nil, errors.New("has no credential")
	}
	value := strings.TrimSpace(f.scheme + " " + conn.Password)
	base := baseTransport(conn)
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		r.Header.Set(f.header, value)
		return base.RoundTrip(r)
	}), nil
}

// baseTransport is the transport a credential header is set on, verifying
// the upstream's certificate unless the connection says insecureTLS, as
// commons-db's own clients for it do.
func baseTransport(conn models.Connection) *http.Transport {
	transport := &http.Transport{TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 60 * time.Second}
	if conn.InsecureTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return transport
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Routes reports whether an endpoint routes https traffic to host:port,
// whose tunnel must then be decrypted so each request can be judged.
func (d *Dispatcher) Routes(hostport string) bool {
	hostport = withPort(hostport, "https")
	return slices.ContainsFunc(d.routes, func(r *route) bool { return r.scheme == "https" && r.hostport == hostport })
}

// Decision is what the dispatcher made of one request. A refused request has
// Status set. An authenticated one has Upstream, a copy without the
// placeholder, to send through Transport; the request the client sent is
// left as it was, for the record.
type Decision struct {
	Status    int
	Reason    string
	Endpoint  string
	Upstream  *http.Request
	Transport http.RoundTripper
}

func refuse(endpoint string, format string, args ...any) Decision {
	return Decision{Status: http.StatusForbidden, Endpoint: endpoint, Reason: fmt.Sprintf(format, args...)}
}

// Decide routes one request, authorizes it for caller, and authenticates it.
// A nil caller, from a proxy that verifies no one, matches no policy. Its URL
// must be absolute: a request decrypted from a tunnel carries its destination.
func (d *Dispatcher) Decide(caller *identity.Caller, r *http.Request) Decision {
	body := scanBody(r)
	for _, raw := range []string{r.URL.String(), r.RequestURI, r.Host} {
		if d.containsPlaceholder(raw) {
			return refuse("", "credential placeholder in the URL is an exfiltration attempt")
		}
	}
	if d.containsPlaceholder(string(body)) {
		return refuse("", "credential placeholder in the request body is an exfiltration attempt")
	}
	route, target, verb, operation := d.matchRoute(r, body)
	for name, values := range r.Header {
		for _, value := range values {
			if !d.containsPlaceholder(value) {
				continue
			}
			if route == nil || len(values) > 1 || !route.matchesCredentialHeader(name, value) {
				return refuse(endpointName(route), "credential placeholder in header %s is not this endpoint's", name)
			}
		}
	}
	if route == nil {
		return Decision{Reason: "no endpoint routes it; forwarded without credentials"}
	}
	name := route.policy.Name
	if requestPath := r.URL.EscapedPath(); requestPath != "" && cleanPath(requestPath) != requestPath {
		return refuse(name, "request path is not canonical")
	}
	permittedBy, reason := d.authorize(caller, route, target, verb, operation)
	if permittedBy == "" {
		return refuse(name, "%s:%s %s", target, verbOf(verb, operation), reason)
	}
	header := r.Header.Get(route.family.header)
	authenticate := false
	switch route.policy.Inject.Mode {
	case "", endpoint.InjectPlaceholder:
		authenticate = route.matchesCredentialHeader(route.family.header, header)
	case endpoint.InjectAdd:
		authenticate = header == "" || route.matchesCredentialHeader(route.family.header, header)
	case endpoint.InjectReplace:
		authenticate = true
	}
	if !authenticate {
		return Decision{Endpoint: name, Reason: fmt.Sprintf("%s:%s permitted by %s; forwarded with the client's own credentials", target, verbOf(verb, operation), permittedBy)}
	}
	upstream := r.Clone(r.Context())
	upstream.Header.Del(route.family.header)
	return Decision{Endpoint: name, Upstream: upstream, Transport: route.transport,
		Reason: fmt.Sprintf("%s:%s permitted by %s; authenticated by %s", target, verbOf(verb, operation), permittedBy, route.policy.Connection)}
}

// matchRoute finds the endpoint that routes r, and the access r decodes to
// there: the most specific one, by path prefix and then by match. New refuses
// endpoints that could tie.
func (d *Dispatcher) matchRoute(r *http.Request, body []byte) (found *route, target, verb, operation string) {
	hostport := withPort(r.URL.Host, r.URL.Scheme)
	requestPath := r.URL.EscapedPath()
	if requestPath == "" {
		requestPath = "/"
	}
	best := 0
	for _, candidate := range d.routes {
		if candidate.scheme != r.URL.Scheme || candidate.hostport != hostport {
			continue
		}
		rel, under := strings.CutPrefix(requestPath, candidate.prefix)
		if !under || rel != "" && !strings.HasPrefix(rel, "/") {
			continue
		}
		if rel == "" {
			rel = "/"
		}
		t, v, op := candidate.family.access(r, rel, body)
		if rank := candidate.specificity(t); rank > best {
			best, found, target, verb, operation = rank, candidate, t, v, op
		}
	}
	return found, target, verb, operation
}

// authorize is Cedar's decision over one access by caller, across the rules
// of every EgressPolicy whose principals match it: forbidden when any rule
// forbids it, else permitted by the first rule that permits it, else denied.
// permittedBy names that rule; it is empty when reason says why not.
func (d *Dispatcher) authorize(caller *identity.Caller, r *route, target, verb, operation string) (permittedBy, reason string) {
	for _, pol := range d.policies {
		if !pol.MatchesCaller(caller) {
			continue
		}
		for i, rule := range pol.Spec.Rules {
			if !rule.MatchesEndpoint(r.policy.Name) || !slices.ContainsFunc(rule.Actions, func(action string) bool { return r.matchesAction(action, target, verb, operation) }) {
				continue
			}
			if rule.Effect == endpoint.Forbid {
				return "", "is forbidden by " + pol.RuleName(i)
			}
			if permittedBy == "" {
				permittedBy = pol.RuleName(i)
			}
		}
	}
	if permittedBy == "" {
		return "", "is not permitted to this caller by any EgressPolicy rule for " + r.policy.Name + " (default deny)"
	}
	return permittedBy, ""
}

func (r *route) matchesAction(action, target, verb, operation string) bool {
	ruleTarget, ruleVerb, _ := endpoint.SplitAction(action)
	if ruleVerb != "*" && ruleVerb != verb && (operation == "" || !operationMatch(ruleVerb, operation)) {
		return false
	}
	return ruleTarget == r.family.target || r.family.targetMatch(ruleTarget, target)
}

// matchesCredentialHeader reports whether value is this endpoint's placeholder
// in its credential header, bare or after one scheme such as Bearer or token.
func (r *route) matchesCredentialHeader(name, value string) bool {
	if r.placeholder == "" || !strings.EqualFold(name, r.family.header) {
		return false
	}
	if value == r.placeholder {
		return true
	}
	scheme, token, ok := strings.Cut(value, " ")
	return ok && scheme != "" && token == r.placeholder
}

// containsPlaceholder reports whether text holds any endpoint's placeholder.
func (d *Dispatcher) containsPlaceholder(text string) bool {
	return text != "" && slices.ContainsFunc(d.routes, func(r *route) bool { return r.placeholder != "" && strings.Contains(text, r.placeholder) })
}

// verbOf is how a decision names an access: by its operation when known.
func verbOf(verb, operation string) string {
	if operation != "" {
		return operation
	}
	return verb
}

func endpointName(r *route) string {
	if r == nil {
		return ""
	}
	return r.policy.Name
}

// scanBody reads a bounded prefix of the body and puts it back for the
// transport.
func scanBody(r *http.Request) []byte {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	var scanned bytes.Buffer
	_, _ = scanned.ReadFrom(io.LimitReader(r.Body, maxScannedBody))
	rest := r.Body
	r.Body = readCloser{io.MultiReader(bytes.NewReader(scanned.Bytes()), rest), rest}
	return scanned.Bytes()
}

type readCloser struct {
	io.Reader
	io.Closer
}

func cleanPath(requestPath string) string {
	clean := path.Clean(requestPath)
	if strings.HasSuffix(requestPath, "/") && clean != "/" {
		clean += "/"
	}
	return clean
}

func withPort(host, scheme string) string {
	if u, err := url.Parse("//" + host); err == nil && u.Port() != "" {
		return strings.ToLower(host)
	}
	if scheme == "https" {
		return strings.ToLower(host) + ":443"
	}
	return strings.ToLower(host) + ":80"
}
