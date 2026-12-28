package accessgateway

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/flanksource/commons-db/cloud/cloudflare"
	"golang.org/x/oauth2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/internal/accessresources"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/gateway"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/reach"
)

const (
	// kept is how long a stored credential goes on after its source went away. Without an
	// end, somebody who removed a Secret would wait in vain for the key to stop.
	kept = 15 * time.Minute
	// pausing is how long a version that did not work is not tried again.
	pausing = 10 * time.Minute
)

// PublisherOptions are what a publisher is made of.
type PublisherOptions struct {
	Options
	// Files is the directory with access-gateway.js and access-gateway.wasm.
	Files string
	// Cloudflare is the API of an account. It is Account, but for tests.
	Cloudflare func(account, token string) (*cloudflare.Client, error)
	// Patience is how long a version may take to answer where there is one to go back to.
	Patience time.Duration
}

// Account is an account at Cloudflare's own API.
func Account(account, token string) (*cloudflare.Client, error) {
	return cloudflare.New(cloudflare.Options{AccountID: account, Token: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})})
}

// Publisher keeps a gateway at Cloudflare as the resources say: a Worker, its address,
// and a secret for each connection that a role needs.
type Publisher struct {
	*reading
	PublisherOptions
	settings map[string]string
	files    []cloudflare.Module
	account  *Connections
	outside  http.RoundTripper

	// api is that of the last token that worked, which has to do once there is no other.
	api *cloudflare.Client
	// good is when a credential was had last, and stored what this process stored.
	good   map[string]time.Time
	stored map[string]Header
	began  time.Time
	// failed is the release that did not answer, why, and until when it is left alone.
	failed  string
	why     error
	until   time.Time
	healthy atomic.Bool
}

// NewPublisher is a publisher that does nothing before it runs.
func NewPublisher(o PublisherOptions) (*Publisher, error) {
	p := &Publisher{PublisherOptions: o, settings: map[string]string{}, good: map[string]time.Time{}, stored: map[string]Header{}}
	for _, name := range []string{"CLOUDFLARE_ACCOUNT", "CLOUDFLARE_CONNECTION", "CLOUDFLARE_ZONE", "CLOUDFLARE_STORE", "WORKER"} {
		if p.settings[name] = o.Setting(name); p.settings[name] == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	for _, name := range []string{"GATEWAY", "BROKER"} {
		p.settings[name] = o.Setting(name)
	}
	for name, kind := range map[string]string{"access-gateway.js": cloudflare.JavaScriptModule, "access-gateway.wasm": cloudflare.WASM} {
		content, err := os.ReadFile(filepath.Join(o.Files, name))
		if err != nil {
			return nil, fmt.Errorf("the files of the Worker: %w", err)
		}
		p.files = append(p.files, cloudflare.Module{Name: name, ContentType: kind, Content: content})
	}
	slices.SortFunc(p.files, func(a, b cloudflare.Module) int { return cmp.Compare(a.Name, b.Name) })
	var err error
	if p.reading, err = read(o.Options, true, accessresources.Source{Kind: AccessGateways, Namespace: o.Setting("NAMESPACE")}); err != nil {
		return nil, err
	}
	if p.outside, err = o.Client(reach.TLS{}); err != nil {
		return nil, err
	}
	with := p.connections.ConnectionsOptions
	with.Selectors = []policy.ConnectionSelector{{Selector: policy.Selector{Names: []string{p.settings["CLOUDFLARE_CONNECTION"]}}}}
	p.account = NewConnections(with)
	p.began = with.Now()
	return p, nil
}

// Run publishes until ctx is done. What is published stays then.
func (p *Publisher) Run(ctx context.Context) error {
	return p.follower.Run(ctx, keep, p.reconcile, AccessGateways)
}

// ServeHTTP says at /health whether what is wanted is published and answers.
func (p *Publisher) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	if !p.healthy.Load() {
		http.Error(w, "the gateway is not published; see the status of the AccessGateway", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"ok":true}`)
}

// Serve runs until ctx is done, with /health at listener.
func (p *Publisher) Serve(ctx context.Context, listener net.Listener) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	web := &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	ended := make(chan error, 1)
	go func() { defer stop(); ended <- web.Serve(listener) }()
	failed := p.Run(ctx)
	if err := web.Close(); err != nil {
		failed = errors.Join(failed, err)
	}
	if err := <-ended; !errors.Is(err, http.ErrServerClosed) {
		failed = errors.Join(failed, err)
	}
	last, done := context.WithTimeout(context.WithoutCancel(ctx), closing)
	defer done()
	return errors.Join(failed, p.Close(last))
}

func (p *Publisher) reconcile(ctx context.Context) {
	fail := func(err error) {
		if ctx.Err() == nil {
			p.log(event{Event: "publish", Error: oneLine(err)})
		}
		p.healthy.Store(false)
	}
	now, ends, err := p.status.published(ctx)
	if err != nil {
		fail(err)
		return
	}
	objects := p.follower.Objects(accessresources.Connections)
	p.account.Take(objects)
	if ends {
		p.healthy.Store(false)
		if err := p.withdraw(ctx, now); err != nil {
			fail(err)
			p.trouble(ctx, now, err)
		}
		return
	}
	if !p.follower.Read(accessresources.AccessPolicies) || !p.follower.Read(accessresources.Connections) {
		return // or a gateway without roles would replace what is there
	}
	policies, seen := p.take()
	made, err := p.plan(ctx, policies, now)
	if err == nil {
		err = p.publish(ctx, made, now)
	}
	if err != nil {
		fail(err)
		p.trouble(ctx, now, err)
		if made == nil || now.Version != "" {
			return // the status says what the version that runs serves
		}
		for i := range made.serving.Roles {
			if one := &made.serving.Roles[i]; one.Ready {
				one.Ready, one.Reason = false, "the gateway is not published yet"
			}
		}
	}
	p.healthy.Store(err == nil)
	p.say(ctx, made.serving, seen)
	if err == nil {
		p.trouble(ctx, now, nil)
	}
}

func (p *Publisher) trouble(ctx context.Context, now *published, err error) {
	text := ""
	if err != nil {
		text = oneLine(err)
	}
	if now.Problem == text {
		return
	}
	now.Problem = text
	if err := p.status.publish(ctx, now); err != nil && ctx.Err() == nil {
		p.log(event{Event: "status", Error: err.Error()})
	}
}

// plan is what the gateway is to be: the policies with no role that it cannot serve,
// since one would stop the whole Worker, and the credentials of the others.
type plan struct {
	policies    []access.AccessPolicy
	credentials []credentialAt
	headers     map[string]Header
	serving     serving
}

// plan looks for every credential, since the Worker has no way to.
func (p *Publisher) plan(ctx context.Context, policies []access.AccessPolicy, now *published) (*plan, error) {
	upstreams := &planned{publisher: p, ctx: ctx, now: now, asked: map[gateway.Target]answered{}}
	options := gateway.Options{Policies: policies, Upstreams: upstreams, Log: p.log, Verify: func(context.Context, string) (*identity.Caller, error) {
		return nil, errors.New("nobody is served here")
	}}
	checked, err := gateway.New(options)
	if err != nil {
		return nil, err
	}
	roles := checked.Roles()
	made := &plan{headers: map[string]Header{}, serving: servingOf(roles, p.connections.used())}
	ready := map[string]bool{}
	for _, role := range roles {
		ready[role.Role] = role.Err == nil
	}
	for _, one := range policies {
		// Nothing but what counts, so that only a change of that makes another version.
		one.ObjectMeta = metav1.ObjectMeta{Name: one.Name}
		one.Spec.Roles = slices.DeleteFunc(slices.Clone(one.Spec.Roles), func(role access.Role) bool { return !ready[role.Name] })
		if len(one.Spec.Roles) > 0 {
			made.policies = append(made.policies, one)
		}
	}
	slices.SortFunc(made.policies, func(a, b access.AccessPolicy) int { return cmp.Compare(a.Name, b.Name) })
	if len(made.policies) == 0 {
		return made, nil
	}
	if err := access.Validate(made.policies); err != nil {
		return nil, fmt.Errorf("the policies without the roles that this gateway cannot serve: %w", err)
	}
	// Once more, for the credentials of the roles that are left alone.
	upstreams.used = map[string]credentialAt{}
	options.Policies = made.policies
	if checked, err = gateway.New(options); err == nil {
		err = checked.Check()
	}
	if err != nil {
		return nil, err
	}
	for name, one := range upstreams.used {
		made.credentials = append(made.credentials, one)
		if header, is := upstreams.headers()[name]; is {
			made.headers[name] = header
		}
	}
	slices.SortFunc(made.credentials, func(a, b credentialAt) int { return cmp.Compare(a.Name, b.Name) })
	return made, nil
}

// planned are the upstreams of a gateway at Cloudflare, of which nothing is sent here.
type planned struct {
	publisher *Publisher
	ctx       context.Context
	now       *published
	asked     map[gateway.Target]answered
	used      map[string]credentialAt
}

type answered struct {
	at     *credentialAt
	header *Header
	err    error
}

func (u *planned) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("the publisher sends no requests of roles")
}

func (u *planned) headers() map[string]Header {
	found := map[string]Header{}
	for _, one := range u.asked {
		if one.header != nil {
			found[one.at.Name] = *one.header
		}
	}
	return found
}

func (u *planned) Upstream(to gateway.Target) (http.RoundTripper, error) {
	key := to
	key.Address = nil
	got, known := u.asked[key]
	if !known {
		got = u.ask(to)
		u.asked[key] = got
	}
	if got.err != nil {
		return nil, got.err
	}
	if got.at != nil && u.used != nil {
		u.used[got.at.Name] = *got.at
	}
	return u, nil
}

func (u *planned) ask(to gateway.Target) answered {
	if policy.IsService(to.Address.Hostname()) {
		return answered{err: fmt.Errorf("%s is a service of the cluster, which a gateway at Cloudflare cannot reach", to.Address.Host)}
	}
	p := u.publisher
	header, err := p.connections.Header(u.ctx, to)
	if err == nil && header == nil {
		return answered{}
	}
	if err == nil {
		p.good[to.Credential] = p.connections.Now()
		return answered{at: &credentialAt{Name: to.Credential, Secret: SecretName(p.settings["WORKER"], to.Credential), Origin: to.Origin(), Header: header.Name}, header: header}
	}
	away, is := errors.AsType[*gateway.Failure](err)
	last := p.good[to.Credential]
	if last.IsZero() {
		last = p.began
	}
	if !is || away.Status != http.StatusServiceUnavailable || !p.connections.Now().Before(last.Add(kept)) {
		return answered{err: err}
	}
	for _, one := range u.now.Credentials {
		// It goes on with what is stored.
		if one.Name == to.Credential && one.Origin == to.Origin() && u.now.Version != "" {
			p.log(event{Event: "kept", Name: "connection " + one.Name, Reason: oneLine(err)})
			return answered{at: &one}
		}
	}
	return answered{err: err}
}

func document(policies []access.AccessPolicy) ([]byte, error) {
	// A Worker's text module can't be told from none if it is empty.
	text := []byte("# The policies of an AccessGateway, by its publisher.\n")
	for _, one := range policies {
		written, err := yaml.Marshal(one)
		if err != nil {
			return nil, err
		}
		text = append(append(text, "---\n"...), written...)
	}
	return text, nil
}

// client is the API with the token of the connection for it.
func (p *Publisher) client(ctx context.Context) (*cloudflare.Client, error) {
	name := p.settings["CLOUDFLARE_CONNECTION"]
	at := &url.URL{Scheme: "https", Host: "api.cloudflare.com", Path: "/client/v4"}
	header, err := p.account.Header(ctx, gateway.Target{Role: "publisher", Credential: name, Address: at})
	if err != nil {
		return p.api, fmt.Errorf("the API token of Cloudflare: %w", err)
	}
	token, is := bearer(header)
	if !is {
		return p.api, fmt.Errorf("the connection %s has no API token of Cloudflare", name)
	}
	api, err := p.Cloudflare(p.settings["CLOUDFLARE_ACCOUNT"], token)
	if err != nil {
		return p.api, err
	}
	p.api = api
	return api, nil
}

func bearer(header *Header) (string, bool) {
	const scheme = "Bearer "
	if header == nil || header.Name != "Authorization" || len(header.Value) <= len(scheme) || header.Value[:len(scheme)] != scheme {
		return "", false
	}
	return header.Value[len(scheme):], true
}

// answers asks the gateway itself whether a release works.
func (p *Publisher) answers(ctx context.Context, release string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, p.settings["GATEWAY"]+"/health", nil)
	if err != nil {
		return err
	}
	response, err := p.outside.RoundTrip(request)
	if err != nil {
		return errors.New("its address does not answer yet")
	}
	defer func() { _ = response.Body.Close() }()
	var said struct {
		OK      bool   `json:"ok"`
		Release string `json:"release"`
	}
	text, err := io.ReadAll(io.LimitReader(response.Body, 4<<10))
	if response.StatusCode != http.StatusOK || err != nil || json.Unmarshal(text, &said) != nil || !said.OK {
		return fmt.Errorf("its /health answers with status %d; the log of the Worker says why", response.StatusCode)
	}
	if said.Release != release {
		return errors.New("its address still has another version")
	}
	return nil
}
