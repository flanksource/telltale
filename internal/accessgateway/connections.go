package accessgateway

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/flanksource/commons-db/connection/plugin"
	dutyKubernetes "github.com/flanksource/commons-db/kubernetes"
	"github.com/flanksource/commons-db/models"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/flanksource/telltale/internal/accessresources"
	"github.com/flanksource/telltale/pkg/access/gateway"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/reach"
)

// ConnectionsOptions are what connections and their credentials are read with.
type ConnectionsOptions struct {
	Selectors []policy.ConnectionSelector
	// Cluster reads Secrets and ConfigMaps.
	Cluster *dutyKubernetes.Client
	// Plugins may be nil.
	Plugins *plugin.Registry
	// Client reaches services and token endpoints. It has to verify certificates, and to
	// follow no redirect: see reach.Dialer.Client.
	Client func(reach.TLS) (http.RoundTripper, error)
	// Broker is the only place that the tokens in the directory Tokens may go.
	Broker, Tokens string
	// Now is time.Now, but for tests.
	Now func() time.Time
	// Away is for a gateway that runs elsewhere, which gets the header of a connection in
	// place of a transport: see Header.
	Away bool
}

// Connections are the upstreams of a gateway in a cluster: the connections that its
// selectors pick, each with its own credential.
type Connections struct {
	ConnectionsOptions
	plain func() (http.RoundTripper, error)

	mu sync.RWMutex
	// picked are by the names that roles know them by. It is nil until Take.
	picked map[string]*picked
}

var _ gateway.Upstreams = (*Connections)(nil)

func NewConnections(options ConnectionsOptions) *Connections {
	if options.Now == nil {
		options.Now = time.Now
	}
	c := &Connections{ConnectionsOptions: options}
	c.plain = sync.OnceValues(func() (http.RoundTripper, error) { return c.Client(reach.TLS{}) })
	return c
}

// picked is one connection, whose credential is not looked for until it is needed.
type picked struct {
	name, kind, source string
	model              models.Connection
	// reference is of one that a plugin has as a whole. Its address is not known before
	// it is asked for.
	reference *plugin.Reference
	address   *url.URL
	// err is why it cannot be used.
	err    error
	loader *loader
	// bare has its address and certificate authority alone, for a server that needs no
	// credential.
	bare *loader
}

// Take takes up the Connection resources of the gateway's namespace as they are now. The
// credential of one that has not changed is kept.
func (c *Connections) Take(objects []*unstructured.Unstructured) {
	now := map[string]*picked{}
	add := func(one *picked) {
		if other, taken := now[one.name]; taken {
			other.err = errors.New("two of the selected connections have this name: a reference is known by its last part")
			return
		}
		now[one.name] = one
	}
	for _, one := range accessresources.Selected(c.Selectors, objects) {
		add(c.pick(one))
	}
	for _, selector := range c.Selectors {
		for _, text := range selector.Refs {
			add(c.refer(text))
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for name, one := range now {
		if before := c.picked[name]; before != nil && before.err == nil && one.err == nil && reflect.DeepEqual(before.reference, one.reference) && reflect.DeepEqual(before.model, one.model) {
			one.loader, one.bare = before.loader, before.bare
		}
	}
	c.picked = now
}

func (c *Connections) pick(one accessresources.Connection) *picked {
	p := &picked{name: one.Name, kind: one.Model.Type, model: one.Model}
	p.address, p.source, p.err = c.check(one)
	if p.err != nil {
		return p
	}
	p.loader = c.loader(one.Model, nil)
	bare := models.Connection{Name: one.Name, Namespace: one.Model.Namespace, Type: models.ConnectionTypeHTTP, URL: p.address.String(), Certificate: one.Model.Certificate}
	if ca := one.Model.Properties["ca"]; ca != "" {
		bare.Certificate = ca
	}
	p.bare = c.loader(bare, nil)
	return p
}

func (c *Connections) refer(text string) *picked {
	reference, owned := c.Plugins.Owns(text)
	p := &picked{name: text[strings.LastIndex(text, "/")+1:], source: fromPlugin}
	if !owned {
		p.err = errors.New("the gateway has no plugin for its reference")
		return p
	}
	p.name, p.kind, p.reference = lastPart(reference), reference.Type, &reference
	p.loader = c.loader(models.Connection{}, &reference)
	return p
}

func (c *Connections) loader(model models.Connection, reference *plugin.Reference) *loader {
	before := &last{}
	return newLoader(c.Now, c.early(), func(ctx context.Context) (*loaded, error) { return c.load(ctx, model, reference, before) })
}

// Upstream has the connection that a role names. It asks no source of credentials.
func (c *Connections) Upstream(to gateway.Target) (http.RoundTripper, error) {
	if !plainPath(to.Address) {
		return nil, errors.New("its url has a path that could be read in two ways")
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	switch {
	case c.picked == nil:
		return nil, errors.New("the connections have not been read from Kubernetes yet")
	case to.Credential == "" && !policy.IsService(to.Address.Hostname()):
		return c.plain()
	case to.Credential == "":
		return c.consented(to)
	}
	one := c.picked[to.Credential]
	if one == nil {
		return nil, fmt.Errorf("the gateway selects no connection %s", to.Credential)
	}
	if one.err != nil {
		return nil, fmt.Errorf("the connection %s cannot be used: %w", one.name, one.err)
	}
	if one.address != nil && !within(to.Address, one.address) {
		return nil, fmt.Errorf("the connection %s is for %s, and not for %s", one.name, one.address, to.Address)
	}
	return sender{one.name, one.loader}, nil
}

// consented is how to reach a service that needs no credential: whoever has the gateway's
// namespace has to have a connection to it, or a policy alone would open any service.
func (c *Connections) consented(to gateway.Target) (http.RoundTripper, error) {
	for _, name := range slices.Sorted(maps.Keys(c.picked)) {
		if one := c.picked[name]; one.err == nil && one.address != nil && within(to.Address, one.address) {
			return sender{one.name, one.bare}, nil
		}
	}
	return nil, fmt.Errorf("%s is a service of the cluster, and the gateway selects no connection with its address", to.Address.Host)
}

// used is one connection in the gateway's status.
type used struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Source string `json:"source"`
}

func (c *Connections) used() []used {
	c.mu.RLock()
	defer c.mu.RUnlock()
	listed := []used{}
	for _, name := range slices.Sorted(maps.Keys(c.picked)) {
		listed = append(listed, used{name, c.picked[name].kind, c.picked[name].source})
	}
	return listed
}

// sender sends the requests of a role as one connection.
type sender struct {
	name   string
	loader *loader
}

func (s sender) RoundTrip(r *http.Request) (*http.Response, error) {
	unsent := func(failed *gateway.Failure) (*http.Response, error) {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, failed
	}
	got, err := s.loader.get(r.Context())
	if err != nil {
		return unsent(failure(s.name, err))
	}
	if !within(r.URL, got.address) {
		return unsent(&gateway.Failure{Status: http.StatusBadGateway, Told: "the credential for this role is for another address" + nothingSent, Err: fmt.Errorf("not sent: the connection %s is for %s", s.name, got.address)})
	}
	response, err := got.transport.RoundTrip(r)
	if err != nil {
		return nil, connecting(err)
	}
	if response.StatusCode == http.StatusUnauthorized {
		s.loader.drop(got)
	}
	return response, nil
}

// connecting leaves out the address of a request, whose query could have a secret, and
// tells apart a service that could not be connected to, which has seen nothing.
func connecting(err error) error {
	if about, is := errors.AsType[*url.Error](err); is {
		err = about.Err
	}
	if dial, is := errors.AsType[*net.OpError](err); is && dial.Op == "dial" {
		return &gateway.Failure{Status: http.StatusBadGateway, Told: "the gateway cannot connect to the service of this role" + nothingSent, Err: fmt.Errorf("not sent: %w", err)}
	}
	return err
}
