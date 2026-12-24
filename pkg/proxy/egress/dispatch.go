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

	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/intercept"
	egresspolicy "github.com/flanksource/telltale/pkg/proxy/policy"
)

// maxScannedBody bounds how much of a request body is scanned for a
// placeholder and decoded into an access.
const maxScannedBody = 1 << 20

// Upstream is the connection an endpoint names: what its type decodes requests
// as, its address, empty for the type's own, and how to authenticate to it.
type Upstream struct {
	Type string
	URL  string
	// Transport authenticates what it sends. It is built once the address is
	// known to be good, and may mint a credential to prove that it can.
	Transport func() (http.RoundTripper, error)
	// Cloudflare are the rules of a cloudflare connection, which needs them.
	Cloudflare *Cloudflare
}

// Connect finds the connection an endpoint names, its secrets resolved.
type Connect func(endpoint.Policy) (Upstream, error)

// Dispatcher is a proxy's endpoints, armed: each with its connection's
// address, placeholder and authenticating transport, and the EgressPolicies
// that say which callers may do what through them, and what changes on the way.
type Dispatcher struct {
	routes   []*route
	policies []egresspolicy.EgressPolicy
	evaluate intercept.Evaluate
}

type route struct {
	policy      endpoint.Policy
	family      *family
	scheme      string
	hostport    string
	prefix      string
	placeholder string
	transport   http.RoundTripper
	cloudflare  *Cloudflare
}

// New arms policies and the EgressPolicies that authorize them, connecting
// each now so a missing one, or an action its type has no verb
// for, fails the start rather than a request. evaluate is for their transforms,
// and may be nil when none has one.
func New(connect Connect, policies []endpoint.Policy, egressPolicies []egresspolicy.EgressPolicy, evaluate intercept.Evaluate) (*Dispatcher, error) {
	if err := endpoint.ValidatePlaceholders(policies); err != nil {
		return nil, err
	}
	// By name, so that the transforms of several policies have an order.
	d := &Dispatcher{evaluate: evaluate, policies: slices.SortedStableFunc(slices.Values(egressPolicies), func(a, b egresspolicy.EgressPolicy) int {
		return strings.Compare(a.Name, b.Name)
	})}
	for _, policy := range policies {
		r, err := newRoute(connect, policy)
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
		if pol.Spec.Transform != nil && evaluate == nil {
			return nil, fmt.Errorf("egress policy %s: nothing here can evaluate its transform", pol.Name)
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

func newRoute(connect Connect, policy endpoint.Policy) (*route, error) {
	if err := ValidateEndpoint(policy); err != nil {
		return nil, err
	}
	upstream, err := connect(policy)
	if err != nil {
		return nil, err
	}
	f, ok := families[upstream.Type]
	if !ok {
		return nil, fmt.Errorf("connection %s is a %s connection; an http proxy endpoint routes to %s", policy.Connection, upstream.Type, strings.Join(Types(), ", "))
	}
	raw := upstream.URL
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
	if f.judged {
		if err := upstream.Cloudflare.validate(policy); err != nil {
			return nil, fmt.Errorf("connection %s: %w", policy.Connection, err)
		}
	}
	r := &route{
		cloudflare: upstream.Cloudflare,
		policy:     policy, family: f, scheme: u.Scheme, hostport: withPort(u.Host, u.Scheme),
		prefix: strings.TrimSuffix(u.EscapedPath(), "/"), placeholder: policy.Placeholder,
	}
	if r.transport, err = upstream.Transport(); err != nil {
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

// RoutesRequest reports whether an endpoint routes r.
func (d *Dispatcher) RoutesRequest(r *http.Request) bool {
	found, _, _, _ := d.matchRoute(r, scanBody(r))
	return found != nil
}

// Routes reports whether an endpoint routes https traffic to host:port,
// whose tunnel must then be decrypted so each request can be judged.
func (d *Dispatcher) Routes(hostport string) bool {
	hostport = withPort(hostport, "https")
	return slices.ContainsFunc(d.routes, func(r *route) bool { return r.scheme == "https" && r.hostport == hostport })
}

// Decision is what the dispatcher made of one request. A refused request has
// Status set. One that is changed or authenticated has Upstream, the request
// to send in its place, through Via; the request the client sent is left as it
// was, for the record.
type Decision struct {
	Status   int
	Reason   string
	Endpoint string
	Upstream *http.Request
	// Cause is why a transform refused the request, which the caller is not told.
	Cause error
	// Access is what a request to Cloudflare would do, and Rules the ids of
	// those that decided it.
	Access *cloudflare.Access
	Rules  []string

	transport http.RoundTripper
	changes   []intercept.Interceptor
	about     intercept.About
}

// Via is what sends Upstream and changes its response: the endpoint's own
// transport, which authenticates it, or else the proxy's.
func (d Decision) Via(proxys http.RoundTripper) http.RoundTripper {
	if d.transport != nil {
		proxys = d.transport
	}
	return intercept.Around(proxys, d.about, d.changes...)
}

func refuse(endpoint string, format string, args ...any) Decision {
	return Decision{Status: http.StatusForbidden, Endpoint: endpoint, Reason: fmt.Sprintf(format, args...)}
}

// Decide routes one request, authorizes it for caller, and authenticates it.
// A nil caller, from a proxy that verifies no one, matches no policy. Its URL
// must be absolute: a request decrypted from a tunnel carries its destination.
func (d *Dispatcher) Decide(caller *identity.Caller, r *http.Request) Decision {
	var body []byte
	if d.scans() {
		body = scanBody(r)
	}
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
	if !canonical(r) {
		return refuse(name, "request path is not canonical")
	}
	about, changes := intercept.About{Caller: caller, Endpoint: name}, d.interceptors(caller, route)
	sent := r
	for _, change := range changes {
		changed, err := change.ChangeRequest(sent, about)
		if err != nil {
			decision := refuse(name, "%s", intercept.ReplyTo(err))
			decision.Cause = err
			return decision
		}
		sent = changed
	}
	if sent != r {
		// What was made is judged as if the client had sent it, and stays with
		// the policies that changed it.
		if d.scans() {
			body = scanBody(sent)
		}
		to, newTarget, newVerb, newOperation := d.matchRoute(sent, body)
		if target, verb, operation = newTarget, newVerb, newOperation; to != route {
			return refuse(name, "a transform sends it past the endpoint")
		}
		if !canonical(sent) || d.containsPlaceholder(sent.URL.String()) || d.containsPlaceholder(string(body)) {
			return refuse(name, "a transform made a request that the endpoint refuses")
		}
	}
	decision := route.decide(d, caller, sent, target, verb, operation)
	if decision.Status != 0 {
		return decision
	}
	if decision.Upstream == nil && len(changes) > 0 {
		decision.Upstream = sent
	}
	if len(changes) > 0 {
		var names []string
		for _, change := range changes {
			names = append(names, change.Name)
		}
		decision.Reason += "; changed by " + strings.Join(names, " and ")
	}
	decision.about, decision.changes = about, changes
	return decision
}

func canonical(r *http.Request) bool {
	requestPath := r.URL.EscapedPath()
	return requestPath == "" || cleanPath(requestPath) == requestPath
}

// interceptors change what passes between caller and an endpoint: the
// transforms of every policy for the caller whose rules name the endpoint,
// whether or not one of its rules permits the request.
func (d *Dispatcher) interceptors(caller *identity.Caller, r *route) []intercept.Interceptor {
	if r.family.judged {
		return r.cloudflare.interceptors()
	}
	var found []intercept.Interceptor
	for _, pol := range d.policies {
		if pol.Spec.Transform == nil || !pol.MatchesCaller(caller) ||
			!slices.ContainsFunc(pol.Spec.Rules, func(rule egresspolicy.Rule) bool { return rule.MatchesEndpoint(r.policy.Name) }) {
			continue
		}
		found = append(found, intercept.Interceptor{
			Name: "policy " + pol.Name, Request: pol.Spec.Transform.Request, Response: pol.Spec.Transform.Response,
			Evaluate: d.evaluate, Credentials: []string{r.family.header},
		})
	}
	return found
}

// decide authorizes and authenticates a request that r routes.
func (r *route) decide(d *Dispatcher, caller *identity.Caller, request *http.Request, target, verb, operation string) Decision {
	name := r.policy.Name
	if r.family.judged {
		return r.judge(caller, request)
	}
	permittedBy, reason := d.authorize(caller, r, target, verb, operation)
	if permittedBy == "" {
		return refuse(name, "%s:%s %s", target, verbOf(verb, operation), reason)
	}
	header := request.Header.Get(r.family.header)
	authenticate := false
	switch r.policy.Inject.Mode {
	case "", endpoint.InjectPlaceholder:
		authenticate = r.matchesCredentialHeader(r.family.header, header)
	case endpoint.InjectAdd:
		authenticate = header == "" || r.matchesCredentialHeader(r.family.header, header)
	case endpoint.InjectReplace:
		authenticate = true
	}
	if !authenticate {
		return Decision{Endpoint: name, Reason: fmt.Sprintf("%s:%s permitted by %s; forwarded with the client's own credentials", target, verbOf(verb, operation), permittedBy)}
	}
	upstream := request.Clone(request.Context())
	upstream.Header.Del(r.family.header)
	return Decision{Endpoint: name, Upstream: upstream, transport: r.transport,
		Reason: fmt.Sprintf("%s:%s permitted by %s; authenticated by %s", target, verbOf(verb, operation), permittedBy, r.policy.Connection)}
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

// scans reports whether bodies matter to any endpoint. A judged one reads its
// own, so a proxy with no other leaves files to stream.
func (d *Dispatcher) scans() bool {
	return slices.ContainsFunc(d.routes, func(r *route) bool { return !r.family.judged || r.placeholder != "" })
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
