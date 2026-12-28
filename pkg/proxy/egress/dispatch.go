package egress

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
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
	// Plain lets URL be without TLS where it is that of a service of a Kubernetes
	// cluster, and nowhere else.
	Plain bool
	// Transport authenticates what it sends. It is built once the address is
	// known to be good, and may mint a credential to prove that it can.
	Transport func() (http.RoundTripper, error)
	// Cloudflare are the rules of a cloudflare connection, which needs them.
	Cloudflare *Cloudflare
	// Policies and Changes are rules and transforms of the connection's own, before
	// those of any EgressPolicy.
	Policies *cedar.Policies
	Changes  []intercept.Interceptor
}

// Connect finds the connection an endpoint names, its secrets resolved.
type Connect func(endpoint.Policy) (Upstream, error)

// Dispatcher is a proxy's endpoints, armed: each with its connection's
// address, placeholder and authenticating transport, and the EgressPolicies
// that say which callers may do what through them, and what changes on the way.
type Dispatcher struct {
	routes []*route
	// MaxBody is how much of a request's body is read before it is decided on, or
	// 0 for 1 MiB. A longer one that has to be decoded is refused.
	MaxBody int64
}

type route struct {
	policy      endpoint.Policy
	kind        string
	family      *family
	scheme      string
	hostport    string
	prefix      string
	placeholder string
	transport   http.RoundTripper
	cloudflare  *Cloudflare
	// policies are the rules of every EgressPolicy for the endpoint, and
	// changes their transforms.
	policies *cedar.Policies
	changes  []intercept.Interceptor
}

// New arms policies and the EgressPolicies that authorize them, connecting
// each now so a missing one, or a rule that its type of connection never meets,
// fails the start rather than a request. evaluate is for their transforms,
// and may be nil when none has one.
func New(connect Connect, policies []endpoint.Policy, egressPolicies []egresspolicy.EgressPolicy, evaluate intercept.Evaluate) (*Dispatcher, error) {
	if err := endpoint.ValidatePlaceholders(policies); err != nil {
		return nil, err
	}
	d := &Dispatcher{}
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
	// By name, so that the transforms of several policies have an order.
	for _, pol := range slices.SortedStableFunc(slices.Values(egressPolicies), func(a, b egresspolicy.EgressPolicy) int { return strings.Compare(a.Name, b.Name) }) {
		if err := d.apply(&pol, evaluate); err != nil {
			return nil, fmt.Errorf("egress policy %s: %w", pol.Name, err)
		}
	}
	return d, nil
}

// apply adds a policy to the endpoints it is for. Those the proxy does not
// have are left to the definition's static check: a policy may name another
// proxy's endpoints, and is then checked against every type of connection.
func (d *Dispatcher) apply(pol *egresspolicy.EgressPolicy, evaluate intercept.Evaluate) error {
	var on []*route
	var types []string
	for _, r := range d.routes {
		if !slices.Contains(pol.Spec.Endpoints, r.policy.Name) {
			continue
		}
		if r.family.judged {
			return fmt.Errorf("endpoint %s is decided by its connection's own policies", r.policy.Name)
		}
		on, types = append(on, r), append(types, r.kind)
	}
	if len(on) < len(pol.Spec.Endpoints) {
		types = ruled()
	}
	against, err := schema(types)
	if err != nil {
		return err
	}
	if err := checkPolicy(pol, against, types); err != nil {
		return err
	}
	if pol.Spec.Transform != nil && evaluate == nil {
		return errors.New("nothing here can evaluate its transform")
	}
	own, err := pol.CedarPolicies()
	if err != nil {
		return err
	}
	for _, r := range on {
		if r.policies, err = r.policies.With(pol.Name+"/", own); err != nil {
			return err
		}
		if pol.Spec.Transform != nil {
			r.changes = append(r.changes, intercept.Interceptor{
				Name: "policy " + pol.Name, Request: pol.Spec.Transform.Request, Response: pol.Spec.Transform.Response,
				Evaluate: evaluate, Credentials: []string{r.family.header},
			})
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
	// Whoever sets Plain does not decide what is a service.
	service := upstream.Plain && egresspolicy.IsService(u.Hostname()) && egresspolicy.UpstreamAddress(raw) == nil
	if u.Scheme != "https" && !service {
		return nil, fmt.Errorf("connection %s url %s is not https: credentials only travel over TLS", policy.Connection, u.Redacted())
	}
	if f.judged {
		if err := upstream.Cloudflare.validate(policy); err != nil {
			return nil, fmt.Errorf("connection %s: %w", policy.Connection, err)
		}
	}
	r := &route{
		cloudflare: upstream.Cloudflare, policies: cedar.New(),
		policy: policy, kind: upstream.Type, family: f, scheme: u.Scheme, hostport: withPort(u.Host, u.Scheme),
		prefix: strings.TrimSuffix(u.EscapedPath(), "/"), placeholder: policy.Placeholder,
	}
	if upstream.Policies != nil {
		r.policies = upstream.Policies
	}
	for _, change := range upstream.Changes {
		change.Credentials = append(slices.Clone(change.Credentials), f.header)
		r.changes = append(r.changes, change)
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
	found, _ := d.matchRoute(r, d.scanBody(r))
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
		body = d.scanBody(r)
	}
	for _, raw := range []string{r.URL.String(), r.RequestURI, r.Host} {
		if d.containsPlaceholder(raw) {
			return refuse("", "credential placeholder in the URL is an exfiltration attempt")
		}
	}
	if d.containsPlaceholder(string(body)) {
		return refuse("", "credential placeholder in the request body is an exfiltration attempt")
	}
	route, asked := d.matchRoute(r, body)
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
	if !route.canonical(r) {
		return refuse(name, "request path is not canonical")
	}
	if caller == nil && !route.family.judged {
		return refuse(name, "the proxy does not verify who is calling, and policies permit only callers (default deny)")
	}
	about, changes := intercept.About{Caller: caller, Endpoint: name}, route.interceptors()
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
			body = d.scanBody(sent)
		}
		to, changed := d.matchRoute(sent, body)
		if asked = changed; to != route {
			return refuse(name, "a transform sends it past the endpoint")
		}
		if !route.canonical(sent) || d.containsPlaceholder(sent.URL.String()) || d.containsPlaceholder(string(body)) {
			return refuse(name, "a transform made a request that the endpoint refuses")
		}
	}
	decision := route.decide(caller, sent, asked)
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

// needless are escapes of characters that mean the same without one (RFC 3986,
// 2.3). Rules that compare a path as it is written would miss it.
var needless = regexp.MustCompile(`(?i)%(2[de]|3[0-9]|4[1-9a-f]|5[0-9af]|6[1-9a-f]|7[0-9ae])`)

// canonical reports whether every server reads the path as the rules do.
func (r *route) canonical(request *http.Request) bool {
	requestPath := request.URL.EscapedPath()
	if requestPath == "" {
		return true
	}
	if cleanPath(requestPath) != requestPath || r.family.literal && needless.MatchString(requestPath) {
		return false
	}
	return !slices.ContainsFunc(strings.FieldsFunc(request.URL.Path, func(c rune) bool { return c == '/' || c == '\\' }), func(part string) bool { return part == "." || part == ".." })
}

// interceptors change what passes through an endpoint: the transforms of every
// policy for it, whether or not one of its rules permits the request.
func (r *route) interceptors() []intercept.Interceptor {
	if r.family.judged {
		return r.cloudflare.interceptors()
	}
	return r.changes
}

// decide authorizes and authenticates a request that r routes.
func (r *route) decide(caller *identity.Caller, request *http.Request, asked access) Decision {
	name := r.policy.Name
	if r.family.judged {
		return r.judge(caller, request)
	}
	judged := r.policies.Decide(asked.request(name, caller, request))
	rules := strings.Join(judged.Rules, ", ")
	if !judged.Allow {
		decision := refuse(name, "%s is not permitted to this caller by any EgressPolicy for %s (default deny)", asked, name)
		if rules != "" {
			decision.Reason = fmt.Sprintf("%s is forbidden by %s", asked, rules)
		}
		decision.Rules = judged.Rules
		return decision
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
		return Decision{Endpoint: name, Rules: judged.Rules, Reason: fmt.Sprintf("%s permitted by %s; forwarded with the client's own credentials", asked, rules)}
	}
	upstream := request.Clone(request.Context())
	upstream.Header.Del(r.family.header)
	return Decision{Endpoint: name, Upstream: upstream, transport: r.transport, Rules: judged.Rules,
		Reason: fmt.Sprintf("%s permitted by %s; authenticated by %s", asked, rules, r.policy.Connection)}
}

// matchRoute finds the endpoint that routes r, and the access r decodes to
// there: the most specific one, by path prefix and then by match. New refuses
// endpoints that could tie.
func (d *Dispatcher) matchRoute(r *http.Request, body []byte) (found *route, asked access) {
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
		decoded := candidate.family.access(r, rel, body)
		if rank := candidate.specificity(decoded.target); rank > best {
			best, found, asked = rank, candidate, decoded
			asked.path = rel
		}
	}
	return found, asked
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
func (d *Dispatcher) scanBody(r *http.Request) []byte {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	var scanned bytes.Buffer
	limit := d.MaxBody
	if limit == 0 {
		limit = maxScannedBody
	}
	_, _ = scanned.ReadFrom(io.LimitReader(r.Body, limit))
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
