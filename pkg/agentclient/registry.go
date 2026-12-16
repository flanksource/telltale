package agentclient

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Default is the process-wide registry used by built-in tracing kinds.
var Default = NewRegistry()

// Registry tracks connected agents and publishes joins.
type Registry struct {
	Dir         string
	mu          sync.RWMutex
	discoveryMu sync.Mutex
	agents      map[string]*Agent
	failures    map[int]error
	subscribers map[chan *Agent]struct{}
	resolveMu   sync.Mutex
	resolvers   map[string]Resolver
	listMu      sync.Mutex
	listers     map[string]Lister
}

// Resolver connects, and adds to registry, the agent id names when local
// discovery cannot find it, such as a deployed target reached over HTTP.
type Resolver func(ctx context.Context, registry *Registry, id string) error

// SetResolver makes resolver answer every id starting with prefix,
// replacing the one set for prefix before.
func (r *Registry) SetResolver(prefix string, resolver Resolver) {
	if prefix == "" || resolver == nil {
		panic("agentclient: SetResolver needs a prefix and a resolver")
	}
	r.resolveMu.Lock()
	defer r.resolveMu.Unlock()
	if r.resolvers == nil {
		r.resolvers = map[string]Resolver{}
	}
	r.resolvers[prefix] = resolver
}

// Resolve connects the agent id names through the resolver of its prefix,
// unless it is already connected; claimed is false for an id no resolver
// answers, which only discovery can find.
func (r *Registry) Resolve(ctx context.Context, id string) (claimed bool, err error) {
	r.resolveMu.Lock()
	defer r.resolveMu.Unlock()
	for prefix, resolver := range r.resolvers {
		if !strings.HasPrefix(id, prefix) {
			continue
		}
		if r.ByID(id) != nil {
			return true, nil
		}
		if err := resolver(ctx, r, id); err != nil {
			return true, fmt.Errorf("connect agent %q: %w", id, err)
		}
		if r.ByID(id) == nil {
			return true, fmt.Errorf("connect agent %q: its resolver added no agent of that id", id)
		}
		return true, nil
	}
	return false, nil
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{agents: make(map[string]*Agent), subscribers: make(map[chan *Agent]struct{})}
}

// Add registers an authenticated agent.
func (r *Registry) Add(agent *Agent) error {
	if agent == nil || agent.Hello.AgentID == "" {
		return fmt.Errorf("agent registry: missing agent identity")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.add(agent)
}

func (r *Registry) add(agent *Agent) error {
	if _, exists := r.agents[agent.Hello.AgentID]; exists {
		return fmt.Errorf("agent registry: duplicate agent %q", agent.Hello.AgentID)
	}
	for subscriber := range r.subscribers {
		if len(subscriber) == cap(subscriber) {
			return fmt.Errorf("agent registry: join subscriber is full")
		}
	}
	r.agents[agent.Hello.AgentID] = agent
	for subscriber := range r.subscribers {
		subscriber <- agent
	}
	go r.removeOnDisconnect(agent)
	return nil
}

func (r *Registry) addHub(agent *Agent) error {
	if agent == nil || agent.Hello.AgentID == "" {
		return fmt.Errorf("hub agent missing identity")
	}
	id := agent.Hello.AgentID
	numeric := strings.TrimPrefix(strings.TrimPrefix(id, "+"), "-")
	if numeric != "" && strings.Trim(numeric, "0123456789") == "" {
		return fmt.Errorf("hub agent identity %q is numeric", id)
	}
	if strings.HasPrefix(id, "hub/") {
		return fmt.Errorf("hub agent identity %q uses reserved namespace", id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.agents[id] != nil {
		return fmt.Errorf("hub agent identity %q collision", id)
	}
	agent.Hello.AgentID = "hub/" + id
	return r.add(agent)
}

func (r *Registry) removeOnDisconnect(agent *Agent) {
	<-agent.done
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.agents[agent.Hello.AgentID] == agent {
		delete(r.agents, agent.Hello.AgentID)
	}
}

// ByID returns a connected agent by identity.
func (r *Registry) ByID(id string) *Agent {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.agents[id]
}

// ByPID returns a connected agent for a process.
func (r *Registry) ByPID(pid int) *Agent {
	if pid <= 0 {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, agent := range r.agents {
		if agent.localPID == pid {
			return agent
		}
	}
	return nil
}

// HasProbe reports whether the process has a connected agent advertising probe.
func (r *Registry) HasProbe(pid int, probe string) bool {
	agent := r.ByPID(pid)
	return agent != nil && agent.HasProbe(probe)
}

// HasProbe reports whether the agent advertises probe.
func (a *Agent) HasProbe(name string) bool {
	for _, probe := range a.Hello.Probes {
		if probe.Name == name {
			return true
		}
	}
	return false
}

// agentDialTimeout bounds how long one local agent may take to answer its hello.
const agentDialTimeout = 5 * time.Second

// DiscoverFailure is why the last discovery could not connect the local agent
// of pid, or nil when it connected or was not seen.
func (r *Registry) DiscoverFailure(pid int) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.failures[pid]
}

func (r *Registry) discoverFailures() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var result []string
	for _, err := range r.failures {
		result = append(result, err.Error())
	}
	sort.Strings(result)
	return result
}

// dialEndpoints dials every endpoint concurrently, each bounded by
// agentDialTimeout, and returns the agents that answered and the errors of
// those that did not.
func dialEndpoints(ctx context.Context, endpoints []Endpoint) (map[int]*Agent, map[int]error) {
	type result struct {
		endpoint Endpoint
		agent    *Agent
		err      error
	}
	results := make(chan result, len(endpoints))
	for _, endpoint := range endpoints {
		go func() {
			dialCtx, cancel := context.WithTimeout(ctx, agentDialTimeout)
			defer cancel()
			agent, err := Dial(dialCtx, endpoint)
			results <- result{endpoint, agent, err}
		}()
	}
	agents, failures := map[int]*Agent{}, map[int]error{}
	for range endpoints {
		res := <-results
		if res.err != nil {
			failures[res.endpoint.PID] = fmt.Errorf("discover pid %d: %w", res.endpoint.PID, res.err)
			continue
		}
		res.agent.localPID = res.endpoint.PID
		agents[res.endpoint.PID] = res.agent
	}
	return agents, failures
}

// Discover connects newly discovered local agents. An agent that cannot be
// dialed or does not answer is logged, skipped and kept out of the registry,
// so it cannot fail discovery of the others; DiscoverFailure reports why.
func (r *Registry) Discover(ctx context.Context, dir string) error {
	r.discoveryMu.Lock()
	defer r.discoveryMu.Unlock()
	if dir == "" {
		dir = r.Dir
	}
	var endpoints []Endpoint
	var err error
	if dir == "" {
		endpoints, err = Discover()
	} else {
		endpoints, err = DiscoverIn(dir)
	}
	if err != nil {
		return err
	}
	var pending []Endpoint
	for _, endpoint := range endpoints {
		if r.ByID(strconv.Itoa(endpoint.PID)) == nil {
			pending = append(pending, endpoint)
		}
	}
	agents, failures := dialEndpoints(ctx, pending)
	for _, err := range failures {
		log.Printf("agent discovery: skipping agent: %v", err)
	}
	r.mu.Lock()
	r.failures = failures
	r.mu.Unlock()
	var errs []error
	for _, agent := range agents {
		if err := r.Add(agent); err != nil {
			errs = append(errs, err, agent.Close())
		}
	}
	return errors.Join(errs...)
}

// Match returns agents whose labels or resource match every predicate.
func (r *Registry) Match(selector map[string]string) []*Agent {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var result []*Agent
	for _, agent := range r.agents {
		matched := true
		for key, value := range selector {
			if agent.Hello.Resource[key] != value && agent.Hello.Labels[key] != value {
				matched = false
				break
			}
		}
		if matched {
			result = append(result, agent)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Hello.AgentID < result[j].Hello.AgentID })
	return result
}

// Subscribe returns join notifications until unsubscribe is called.
func (r *Registry) Subscribe() (<-chan *Agent, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch := make(chan *Agent, 256)
	r.subscribers[ch] = struct{}{}
	var once sync.Once
	return ch, func() { once.Do(func() { r.mu.Lock(); defer r.mu.Unlock(); delete(r.subscribers, ch); close(ch) }) }
}
