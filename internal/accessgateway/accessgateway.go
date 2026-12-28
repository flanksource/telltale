// Package accessgateway is the access gateway as a server of its own, for Kubernetes. It
// opens the roles of the broker's AccessPolicy resources with the credentials of the
// Connection resources in its own namespace, which it looks for when a request needs them.
package accessgateway

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/flanksource/commons-db/connection/plugin"
	dutyKubernetes "github.com/flanksource/commons-db/kubernetes"
	"github.com/flanksource/commons/logger"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/flanksource/telltale/internal/accessresources"
	"github.com/flanksource/telltale/internal/callers"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/gateway"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/reach"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

const (
	// Tokens is the only directory with a token that a Connection can name.
	Tokens = "/var/run/secrets/telltale"
	// retry is how long a status that could not be written waits.
	retry = time.Minute
)

// Options are what a server is made of.
type Options struct {
	// Setting is one by its name, or nothing: GATEWAY, BROKER and the others.
	Setting func(name string) string
	// Resources has the policies, the connections and the gateway's own resource.
	Resources dynamic.Interface
	// Kubernetes reads Secrets and ConfigMaps, at the API server of Config.
	Kubernetes kubernetes.Interface
	Config     *rest.Config
	// Client reaches everything else, as reach.Dialer.Client does.
	Client func(reach.TLS) (http.RoundTripper, error)
	// Tokens is the directory with the gateway's token for its broker.
	Tokens string
	// Log prints an entry, which holds no secret.
	Log func(entry any)
	// Now is time.Now, but for tests of how long credentials are kept.
	Now func() time.Time
}

// Reach is what a server is to reach: the internet and services of the cluster, but not
// its API server, whose addresses are those of never.
func Reach(never []netip.Addr) func(reach.TLS) (http.RoundTripper, error) {
	return func(settings reach.TLS) (http.RoundTripper, error) {
		client, err := reach.Dialer{Cluster: true, Never: never}.Client(settings)
		if err != nil {
			return nil, err
		}
		return client.RoundTripper(), nil
	}
}

// APIServers are the addresses of the cluster's API server, by its URL and by the
// variable that each pod has.
func APIServers(ctx context.Context, config *rest.Config) ([]netip.Addr, error) {
	at, err := url.Parse(config.Host)
	if err != nil {
		return nil, fmt.Errorf("the address of the API server: %w", err)
	}
	hosts := []string{at.Hostname()}
	if at.Hostname() == "" {
		hosts = []string{config.Host}
	}
	if own := os.Getenv("KUBERNETES_SERVICE_HOST"); own != "" {
		hosts = append(hosts, own)
	}
	var found []netip.Addr
	for _, host := range hosts {
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, fmt.Errorf("the address of the API server: %w", err)
		}
		for _, one := range addresses {
			found = append(found, one.Unmap())
		}
	}
	return found, nil
}

// reading is what a gateway knows of its resources, wherever it runs.
type reading struct {
	log         func(any)
	broker      []identity.Config
	policies    []policy.Selector
	follower    *accessresources.Follower
	connections *Connections
	plugins     *plugin.Registry
	status      *status
	// before is what was logged last.
	before map[string]string
}

// Server answers for the gateway.
type Server struct {
	*reading
	keys    *callers.Environment
	current atomic.Pointer[gateway.Gateway]
	// stopping is set once no more requests are to come here.
	stopping atomic.Bool
}

// New is a server that knows its policies once it runs.
func New(o Options) (*Server, error) {
	r, err := read(o, false)
	if err != nil {
		return nil, err
	}
	keys, err := o.Client(reach.TLS{})
	if err != nil {
		return nil, err
	}
	return &Server{reading: r, keys: &callers.Environment{Documents: accessresources.NewDocuments(keys)}}, nil
}

// read has the settings that every gateway needs. away is for one outside the cluster.
func read(o Options, away bool, more ...accessresources.Source) (*reading, error) {
	for _, name := range []string{"GATEWAY", "BROKER", "POLICIES_NAMESPACE", "CONNECTIONS", "NAMESPACE", "NAME"} {
		if o.Setting(name) == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	if at := o.Setting("NAMESPACE"); at == o.Setting("POLICIES_NAMESPACE") {
		return nil, fmt.Errorf("NAMESPACE and POLICIES_NAMESPACE are both %s: a gateway can read the Secrets of its namespace, so it cannot be in that of its broker", at)
	}
	if _, err := access.NewGateway(nil, o.Setting("GATEWAY")); err != nil {
		return nil, fmt.Errorf("GATEWAY: %w", err)
	}
	broker := []identity.Config{{Name: "broker", Issuer: o.Setting("BROKER"), Audience: o.Setting("GATEWAY")}}
	if err := identity.ValidateConfigs(broker); err != nil {
		return nil, fmt.Errorf("BROKER and GATEWAY: %w", err)
	}
	policies, err := accessresources.ReadSelectors[policy.Selector]("POLICIES", o.Setting("POLICIES"))
	if err != nil {
		return nil, err
	}
	picks, err := accessresources.ReadSelectors[policy.ConnectionSelector]("CONNECTIONS", o.Setting("CONNECTIONS"))
	if err != nil {
		return nil, err
	}
	s := &reading{log: o.Log, broker: broker, policies: policies,
		status: &status{resource: o.Resources.Resource(AccessGateways).Namespace(o.Setting("NAMESPACE")), name: o.Setting("NAME")}, before: map[string]string{}}
	if s.follower, err = accessresources.New(o.Resources, append(more,
		accessresources.Source{Kind: accessresources.AccessPolicies, Namespace: o.Setting("POLICIES_NAMESPACE")},
		accessresources.Source{Kind: accessresources.Connections, Namespace: o.Setting("NAMESPACE")})...); err != nil {
		return nil, err
	}
	// Never $PATH: whoever can put a program there would get the credentials.
	if directory := o.Setting(plugin.DirVariable); directory != "" {
		s.plugins = plugin.Open(plugin.Options{Host: "telltale-access-gateway", Timeout: loading, Binaries: plugin.Discover(plugin.SearchPath{Dirs: directory})})
	}
	s.connections = NewConnections(ConnectionsOptions{
		Selectors: picks, Plugins: s.plugins, Client: o.Client, Broker: o.Setting("BROKER"), Tokens: o.Tokens, Now: o.Now, Away: away,
		Cluster: dutyKubernetes.NewKubeClient(logger.GetLogger("k8s"), o.Kubernetes, o.Config),
	})
	return s, nil
}

// Run follows the resources until ctx is done. The policies are enough to begin with.
func (s *Server) Run(ctx context.Context) error {
	return s.follower.Run(ctx, retry, s.reconcile, accessresources.AccessPolicies)
}

// Close releases the leases of plugins, and stops them.
func (s *reading) Close(ctx context.Context) error {
	if err := s.plugins.Close(ctx); err != nil {
		// Its text can be a plugin's own.
		return errors.New("a lease could not be released, or a plugin not stopped")
	}
	return nil
}

func (s *Server) reconcile(ctx context.Context) {
	served, seen := s.take()
	made, err := s.gateway(served)
	if err != nil {
		s.log(event{Event: "gateway", Error: err.Error()})
		return
	}
	now := servingOf(made.Roles(), s.connections.used())
	s.current.Store(made)
	s.say(ctx, now, seen)
}

// take has the connections and the policies as they are now, and why others are left out.
func (s *reading) take() (served []access.AccessPolicy, seen map[string]string) {
	if s.follower.Read(accessresources.Connections) {
		s.connections.Take(s.follower.Objects(accessresources.Connections))
	}
	objects := s.follower.Objects(accessresources.AccessPolicies)
	accepted, refused := accessresources.Accept(objects, refusedByBroker)
	labels := map[string]map[string]string{}
	seen = map[string]string{}
	for i, object := range objects {
		if labels[object.GetName()] = object.GetLabels(); refused[i] != nil {
			seen["policy "+object.GetName()] = oneLine(refused[i])
		}
	}
	// After Accept, which has to see what the broker sees: a role's name is taken also by a
	// policy that this gateway does not serve.
	return slices.DeleteFunc(slices.Clone(accepted), func(one access.AccessPolicy) bool {
		return s.policies != nil && !slices.ContainsFunc(s.policies, func(selector policy.Selector) bool {
			return selector.Matches(policy.Selectable{Name: one.Name, Labels: labels[one.Name]})
		})
	}), seen
}

// say logs what is left out, and writes what is served into the status.
func (s *reading) say(ctx context.Context, now serving, seen map[string]string) {
	for _, role := range now.Roles {
		if !role.Ready {
			seen["role "+role.Name] = role.Reason
		}
	}
	s.tell(seen)
	if err := s.status.write(ctx, now); err != nil && ctx.Err() == nil {
		s.log(event{Event: "status", Error: err.Error()})
	}
}

// refusedByBroker leaves out what the broker says in its status that it does not use,
// such as a role whose key it does not have. Another policy may have the role's name then.
func refusedByBroker(object *unstructured.Unstructured, _ *access.AccessPolicy) error {
	conditions, _, _ := unstructured.NestedSlice(object.Object, "status", "conditions")
	for _, one := range conditions {
		condition, _ := one.(map[string]any)
		if condition["type"] == "Ready" && condition["reason"] == "Refused" && condition["observedGeneration"] == object.GetGeneration() {
			return errors.New("the access broker does not use it, as its status says")
		}
	}
	return nil
}

func (s *Server) gateway(policies []access.AccessPolicy) (*gateway.Gateway, error) {
	return gateway.New(gateway.Options{
		Policies: policies, Upstreams: s.connections, Log: s.log,
		Verify: func(_ context.Context, raw string) (*identity.Caller, error) { return s.keys.Workload(s.broker, raw) },
		Transform: func(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
			return transform.Evaluate(expression, variables)
		},
	})
}

// event is one line of the log about a resource.
type event struct {
	Event  string `json:"event"`
	Name   string `json:"name,omitempty"`
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
}

// tell logs what is left out, once for each reason.
func (s *reading) tell(seen map[string]string) {
	for name, why := range seen {
		if s.before[name] != why {
			s.log(event{Event: "left-out", Name: name, Reason: why})
		}
	}
	s.before = seen
}

func oneLine(err error) string { return strings.ReplaceAll(err.Error(), "\n", "; ") }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	current := s.current.Load()
	switch {
	case r.URL.Path == "/health" && s.stopping.Load():
		http.Error(w, "the gateway is stopping", http.StatusServiceUnavailable)
	case current == nil:
		http.Error(w, "the policies have not been read from Kubernetes yet", http.StatusServiceUnavailable)
	case r.URL.Path == "/health":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	default:
		current.ServeHTTP(w, r)
	}
}

// Limits are how long clients may take. There is none on an answer, which can be a stream.
type Limits struct {
	// Header is for the head of a request, and Idle for a connection between two.
	Header, Idle time.Duration
	// Grace is what streams have to end by themselves once the server has to stop.
	Grace time.Duration
}

// DefaultLimits fit into the 600 seconds that the operator gives a pod to end, of which
// it waits for 5 before it says so, and closing comes last.
var DefaultLimits = Limits{Header: 10 * time.Second, Idle: 2 * time.Minute, Grace: 585 * time.Second}

// closing is what plugins have to release their leases.
const closing = 5 * time.Second

// Serve runs until ctx is done, and then ends as Limits say.
func (s *Server) Serve(ctx context.Context, listener net.Listener, limits Limits) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	web := &http.Server{Handler: s, ReadHeaderTimeout: limits.Header, IdleTimeout: limits.Idle, MaxHeaderBytes: 64 << 10}
	ended := make(chan error, 2)
	go func() { ended <- web.Serve(listener) }()
	go func() { ended <- s.Run(ctx) }()
	var failed error
	select {
	case failed = <-ended:
	case <-ctx.Done():
	}
	if ctx.Err() != nil {
		failed = nil
	}
	s.stopping.Store(true)
	// It refuses new connections and closes idle ones at once.
	grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), limits.Grace)
	defer cancel()
	if err := web.Shutdown(grace); errors.Is(err, context.DeadlineExceeded) {
		failed = errors.Join(failed, web.Close())
	} else if err != nil {
		failed = errors.Join(failed, err)
	}
	last, done := context.WithTimeout(context.WithoutCancel(ctx), closing)
	defer done()
	return errors.Join(failed, s.Close(last))
}
