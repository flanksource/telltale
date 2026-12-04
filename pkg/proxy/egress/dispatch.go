package egress

import (
	"bytes"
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
	"github.com/flanksource/commons-db/models"

	"github.com/flanksource/telltale/pkg/proxy/endpoint"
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
// address, placeholder and authenticating transport.
type Dispatcher struct {
	routes []*route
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

// New arms policies, hydrating each connection now so a missing one fails
// the start rather than a request.
func New(ctx Connections, policies []endpoint.Policy) (*Dispatcher, error) {
	d := &Dispatcher{}
	for _, policy := range policies {
		r, err := arm(ctx, policy)
		if err != nil {
			return nil, fmt.Errorf("endpoint %s: %w", policy.Name, err)
		}
		d.routes = append(d.routes, r)
	}
	return d, nil
}

func arm(ctx Connections, policy endpoint.Policy) (*route, error) {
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
	for _, rule := range policy.Rules {
		for _, action := range rule.Actions {
			target, verb, _ := endpoint.SplitAction(action)
			if err := validAction(f, target, verb); err != nil {
				return nil, fmt.Errorf("action %s: %w", action, err)
			}
		}
	}
	r := &route{
		policy: policy, family: f, scheme: u.Scheme, hostport: withPort(u.Host, u.Scheme),
		prefix: strings.TrimSuffix(u.EscapedPath(), "/"), placeholder: f.placeholder(policy.Name, policy.Connection),
	}
	if r.transport, err = authenticating(ctx, *conn, f); err != nil {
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
	if !strings.HasPrefix(policy.Connection, "connection://") {
		return errors.New("connection is required: a connection://<name> reference")
	}
	if policy.Auth.Mode == "token" {
		return errors.New("auth.mode token is not supported on http proxy endpoints yet: nothing mints proxy-scoped tokens")
	}
	return nil
}

// authenticating is the transport an authenticated request goes upstream
// through: an http connection's own commons-db client, or, for types
// commons-db has no client for yet, one that sets the credential header.
func authenticating(ctx Connections, conn models.Connection, f *family) (http.RoundTripper, error) {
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
	base := &http.Transport{TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 60 * time.Second}
	value := strings.TrimSpace(f.scheme + " " + conn.Password)
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		r.Header.Set(f.header, value)
		return base.RoundTrip(r)
	}), nil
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

// Decide routes, authorizes and authenticates one request. Its URL must be
// absolute: a request decrypted from a tunnel carries its destination.
func (d *Dispatcher) Decide(r *http.Request) Decision {
	body := scanBody(r)
	for _, raw := range []string{r.URL.String(), r.RequestURI, r.Host} {
		if d.carries(raw) {
			return refuse("", "credential placeholder in the URL is an exfiltration attempt")
		}
	}
	if d.carries(string(body)) {
		return refuse("", "credential placeholder in the request body is an exfiltration attempt")
	}
	route, target, verb, operation := d.route(r, body)
	for name, values := range r.Header {
		for _, value := range values {
			if !d.carries(value) {
				continue
			}
			if route == nil || len(values) > 1 || !route.carriesIn(name, value) {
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
	if reason, ok := route.authorize(target, verb, operation); !ok {
		return refuse(name, "%s:%s %s", target, verbOf(verb, operation), reason)
	}
	header := r.Header.Get(route.family.header)
	authenticate := false
	switch route.policy.Inject.Mode {
	case "", endpoint.InjectPlaceholder:
		authenticate = route.carriesIn(route.family.header, header)
	case endpoint.InjectAdd:
		authenticate = header == "" || route.carriesIn(route.family.header, header)
	case endpoint.InjectReplace:
		authenticate = true
	}
	if !authenticate {
		return Decision{Endpoint: name, Reason: fmt.Sprintf("%s:%s permitted by %s; forwarded with the client's own credentials", target, verbOf(verb, operation), name)}
	}
	upstream := r.Clone(r.Context())
	upstream.Header.Del(route.family.header)
	return Decision{Endpoint: name, Upstream: upstream, Transport: route.transport,
		Reason: fmt.Sprintf("%s:%s permitted by %s; authenticated by %s", target, verbOf(verb, operation), name, route.policy.Connection)}
}

// route is the endpoint that routes r, and the access r decodes to there: an
// endpoint whose match covers the target before one with no match.
func (d *Dispatcher) route(r *http.Request, body []byte) (found *route, target, verb, operation string) {
	hostport := withPort(r.URL.Host, r.URL.Scheme)
	requestPath := r.URL.EscapedPath()
	if requestPath == "" {
		requestPath = "/"
	}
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
		switch {
		case len(candidate.policy.Match) == 0 && found == nil:
			found, target, verb, operation = candidate, t, v, op
		case slices.ContainsFunc(candidate.policy.Match, func(m string) bool { return candidate.family.targetMatch(m, t) }):
			if found == nil || len(found.policy.Match) == 0 {
				found, target, verb, operation = candidate, t, v, op
			}
		}
	}
	return found, target, verb, operation
}

// authorize is Cedar's decision over one access: permitted when no rule
// forbids it and a rule permits it, or when the endpoint has no rules.
func (r *route) authorize(target, verb, operation string) (string, bool) {
	if len(r.policy.Rules) == 0 {
		return "", true
	}
	var permit string
	for i, rule := range r.policy.Rules {
		if !slices.ContainsFunc(rule.Actions, func(action string) bool { return r.covers(action, target, verb, operation) }) {
			continue
		}
		name := rule.Name
		if name == "" {
			name = fmt.Sprintf("%s#%d", r.policy.Name, i)
		}
		if rule.Effect == endpoint.Forbid {
			return "is forbidden by " + name, false
		}
		if permit == "" {
			permit = name
		}
	}
	if permit == "" {
		return "is not permitted by any rule of " + r.policy.Name + " (default deny)", false
	}
	return "", true
}

func (r *route) covers(action, target, verb, operation string) bool {
	ruleTarget, ruleVerb, _ := endpoint.SplitAction(action)
	if ruleVerb != "*" && ruleVerb != verb && (operation == "" || !operationMatch(ruleVerb, operation)) {
		return false
	}
	// A bare action, such as pulls/create, covers every target.
	return ruleTarget == "" || ruleTarget == r.family.target || r.family.targetMatch(ruleTarget, target)
}

// carriesIn reports whether value is this endpoint's placeholder in its
// credential header, bare or after one scheme such as Bearer or token.
func (r *route) carriesIn(name, value string) bool {
	if !strings.EqualFold(name, r.family.header) {
		return false
	}
	if value == r.placeholder {
		return true
	}
	scheme, token, ok := strings.Cut(value, " ")
	return ok && scheme != "" && token == r.placeholder
}

// carries reports whether text holds any endpoint's placeholder.
func (d *Dispatcher) carries(text string) bool {
	return text != "" && slices.ContainsFunc(d.routes, func(r *route) bool { return strings.Contains(text, r.placeholder) })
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
