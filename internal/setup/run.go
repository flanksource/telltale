package setup

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/flanksource/telltale/internal/accessoperator"
	"github.com/flanksource/telltale/internal/calls"
	"github.com/flanksource/telltale/internal/lifetime"
)

// How a run is.
const (
	Running = "running"
	Done    = "done"
	Failed  = "failed"
)

// callTimeout is of one call to Kubernetes.
const callTimeout = 15 * time.Second

// Run is what became of a plan.
type Run struct {
	State  string  `json:"state"`
	Error  string  `json:"error"`
	Events []Event `json:"events"`
	Result Result  `json:"result"`
}

// Event is a call that was made.
type Event struct {
	At      time.Time `json:"at"`
	Call    string    `json:"call"`
	Options []Option  `json:"options"`
	Note    string    `json:"note"`
}

// Option is one of calls.Option, as the page shows it.
type Option struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Result is what a person needs afterwards. Nothing of it is secret.
type Result struct {
	Address string `json:"address"`
	// Ready is whether a broker runs. A ledger has none.
	Ready *bool  `json:"ready,omitempty"`
	Next  []Next `json:"next"`
	Files []File `json:"files"`
	// Key is one that was made in a cloud.
	Key *CloudKey `json:"key,omitempty"`
}

// Next is what to do, with a command if there is one.
type Next struct {
	Title   string `json:"title"`
	Command string `json:"command"`
}

// File is one to download.
type File struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

type run struct {
	id    string
	shown Run
}

// Run is how a run is now, for any session: whose session ended signs in again.
func (s *Service) Run(token, id string) (*Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.of(token); err != nil {
		return nil, err
	}
	for _, one := range s.runs {
		if one.id == id {
			shown := one.shown
			shown.Events = slices.Clone(shown.Events)
			shown.Result.Next = slices.Clone(shown.Result.Next)
			return &shown, nil
		}
	}
	return nil, &Problem{Code: http.StatusNotFound, Text: "There is no such run."}
}

// Apply asks the cluster whether it would take everything, and then makes it. If it
// would not, nothing was made, and the plan is still there.
func (s *Service) Apply(ctx context.Context, token, id string) (string, error) {
	p, err := s.take(token, id)
	if err != nil {
		return "", err
	}
	if err := s.wouldTake(ctx, p); err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		p.busy = false
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session, err := s.of(token)
	if err != nil {
		return "", err
	}
	session.plans = slices.DeleteFunc(session.plans, func(one *plan) bool { return one == p })
	if len(s.runs) == maxRuns {
		s.runs = slices.Delete(s.runs, 0, 1)
	}
	r := &run{id: rand.Text(), shown: Run{State: Running, Events: []Event{}, Result: Result{Next: []Next{}, Files: []File{}}}}
	s.runs = append(s.runs, r)
	lifetime.Start("setup", func() error {
		s.carryOut(r, p)
		return nil
	})
	return r.id, nil
}

func (s *Service) wouldTake(ctx context.Context, p *plan) error {
	// Its plan asked the cloud, which has no try without making it.
	if p.key != nil {
		return nil
	}
	if s.Cluster == nil {
		return conflict("This server can't make anything: it is not in a cluster, or the chart has setup.enabled=false. Apply the manifests yourself, with the secrets filled in.")
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	refused, err := s.Cluster.Refuses(ctx)
	if err != nil {
		return conflict("The cluster does not say what the server may do: %s", p.hide(err.Error()))
	}
	if refused != "" {
		return conflict("The server may not %s in %s. The chart gives it that with setup.enabled=true.", refused, s.namespace())
	}
	for _, one := range p.objects {
		switch err := s.Cluster.Create(ctx, one, true); {
		case apierrors.IsAlreadyExists(err):
			return conflict("The %s %s is there already, and setup changes nothing that is there. Remove it, or choose another name.", one.GetKind(), one.GetName())
		case apierrors.IsNotFound(err) && one.GetKind() == accessoperator.Kind:
			return conflict("The cluster has no resources of the kind AccessBroker. Install the chart with accessBroker.enabled=true.")
		case err != nil:
			return conflict("The cluster would not take the %s %s: %s", one.GetKind(), one.GetName(), p.hide(err.Error()))
		}
	}
	return nil
}

// carryOut makes the objects one after the other, and stops at the first that fails.
func (s *Service) carryOut(r *run, p *plan) {
	if p.key != nil {
		s.makeKey(r, p)
		return
	}
	for i, one := range p.objects {
		s.tell(r, "Kubernetes create "+one.GetKind(), calls.Option{Name: "name", Value: one.GetName()}, calls.Option{Name: "namespace", Value: one.GetNamespace()})
		ctx, cancel := context.WithTimeout(s.life, callTimeout)
		err := s.Cluster.Create(ctx, one, false)
		cancel()
		if err != nil {
			s.note(r, "failed")
			s.end(r, Failed, halfMade(p.objects[:i], one, err)+"\n"+p.hide(err.Error()), Result{Next: []Next{}, Files: []File{}})
			return
		}
		s.note(r, "made")
	}
	if p.broker == "" {
		s.end(r, Done, "", p.result)
		return
	}
	s.await(r, p)
}

// halfMade says what exists, and how to start again.
func halfMade(made []*unstructured.Unstructured, failed *unstructured.Unstructured, err error) string {
	var there []string
	for _, one := range made {
		there = append(there, fmt.Sprintf("The %s %s is there.", one.GetKind(), one.GetName()))
	}
	remove := made
	switch {
	case apierrors.IsAlreadyExists(err):
		there = append(there, fmt.Sprintf("Somebody else made a %s %s meanwhile, which was left as it is.", failed.GetKind(), failed.GetName()))
	case apierrors.ReasonForError(err) == "" || apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err):
		// The answer was lost, and not the request.
		there = append(there, fmt.Sprintf("Whether the %s %s was made is not known.", failed.GetKind(), failed.GetName()))
		remove = append(slices.Clone(made), failed)
	default:
		there = append(there, fmt.Sprintf("The %s %s was not made.", failed.GetKind(), failed.GetName()))
	}
	if len(remove) > 0 {
		there = append(there, "Setup removes nothing. To start again, remove what is there, and make a new plan:")
	}
	for _, one := range remove {
		there = append(there, fmt.Sprintf("kubectl delete %s %s -n %s --ignore-not-found", strings.ToLower(one.GetKind()), one.GetName(), one.GetNamespace()))
	}
	return strings.Join(there, "\n")
}

// await looks at a broker until it runs, is refused, or takes too long.
func (s *Service) await(r *run, p *plan) {
	s.tell(r, "Kubernetes list AccessBroker, again until it is Ready", calls.Option{Name: "name", Value: p.broker}, calls.Option{Name: "namespace", Value: s.namespace()})
	until := s.Now().Add(s.Patience)
	for {
		state, message := s.look(p.broker)
		if message != "" {
			s.note(r, message)
		}
		switch {
		case state == stateReady:
			ready := true
			p.result.Ready = &ready
			s.end(r, Done, "", p.result)
			return
		case state == stateRefused:
			s.end(r, Failed, fmt.Sprintf("The Secret %s and the AccessBroker %s are there, and the operator refuses the broker: %s\nCorrect it with kubectl edit accessbroker %s -n %s", p.broker, p.broker, message, p.broker, s.namespace()), Result{Next: []Next{}, Files: []File{}})
			return
		case !s.Now().Before(until):
			result, ready := p.result, false
			result.Ready = &ready
			result.Next = append([]Next{{Title: "Everything was made, and the broker is not Ready yet. It waits for this: " + message, Command: "kubectl describe accessbroker " + p.broker + " -n " + s.namespace()}}, result.Next...)
			s.end(r, Done, "", result)
			return
		}
		select {
		case <-s.life.Done():
			s.end(r, Failed, "The server stopped. Everything was made, and the broker may be starting.", Result{Next: []Next{}, Files: []File{}})
			return
		case <-time.After(s.Poll):
		}
	}
}

func (s *Service) look(name string) (state, message string) {
	ctx, cancel := context.WithTimeout(s.life, callTimeout)
	defer cancel()
	all, err := s.Cluster.Brokers(ctx)
	if err != nil {
		return stateStarting, "The cluster does not answer: " + err.Error()
	}
	at := slices.IndexFunc(all, func(one unstructured.Unstructured) bool { return one.GetName() == name })
	if at < 0 {
		return stateStarting, "Somebody removed the AccessBroker " + name
	}
	return stateOf(&all[at])
}

// tell adds a call to what the page shows. It never has a secret among its options.
func (s *Service) tell(r *run, call string, options ...calls.Option) {
	event := Event{At: s.Now().UTC(), Call: call, Options: []Option{}}
	for _, one := range options {
		event.Options = append(event.Options, Option{Name: one.Name, Value: fmt.Sprint(one.Value)})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r.shown.Events = append(r.shown.Events, event)
}

// note is of the last call.
func (s *Service) note(r *run, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r.shown.Events[len(r.shown.Events)-1].Note = text
}

func (s *Service) end(r *run, state, problem string, result Result) {
	if result.Files == nil {
		result.Files = []File{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r.shown.State, r.shown.Error, r.shown.Result = state, problem, result
}
