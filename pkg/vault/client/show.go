package client

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Wait reads the result of a request as soon as there is one.
func Wait(ctx context.Context, node *vault.Node, asked *Asked, longest time.Duration) ([]byte, error) {
	over := time.NewTimer(longest)
	defer over.Stop()
	for {
		result, err := Result(ctx, node, asked)
		if !errors.Is(err, ErrNoResult) {
			return result, err
		}
		select {
		case <-over.C:
			return nil, err
		case <-ctx.Done():
			return nil, err
		case <-time.After(2 * time.Second):
		}
	}
}

// Shown is a request as somebody who has to agree sees it. All of it is from
// what was signed.
type Shown struct {
	ID        string `json:"id"`
	Secret    string `json:"secret"`
	Operation string `json:"operation"`
	// Kind is what the operation does with the secret, and HTTP or GitHub where
	// it goes and what comes of it.
	Kind   policy.OperationKind `json:"kind,omitempty"`
	HTTP   *policy.HTTP         `json:"http,omitempty"`
	GitHub *policy.GitHub       `json:"github,omitempty"`
	// Policy is the one in force. A reshare gives its holders new shares.
	Policy        string         `json:"policy,omitempty"`
	Organizations []string       `json:"organizations,omitempty"`
	Holders       []policy.Group `json:"holders,omitempty"`
	Input         map[string]any `json:"input,omitempty"`
	Reason        string         `json:"reason,omitempty"`
	By            string         `json:"by"`
	Executor      string         `json:"executor"`
	Expires       time.Time      `json:"expires"`
	// Agreed are the holders of each group who gave their share.
	Agreed map[string][]string `json:"agreed,omitempty"`
	// Refused are those who did not, and why.
	Refused map[string]string `json:"refused,omitempty"`
	Done    bool              `json:"done"`
	// Cautions are what somebody has to know of who else could get at the secret.
	Cautions []string `json:"cautions,omitempty"`
	// Problem is why it cannot be approved here now.
	Problem string `json:"problem,omitempty"`
}

func shown(state *vault.State, r *vault.Record[vault.Request]) Shown {
	s := Shown{ID: r.ID, Secret: r.Body.Secret, Operation: r.Body.Operation, Input: r.Body.Input, Reason: r.Body.Reason, By: r.By, Executor: r.Body.Executor, Expires: r.Body.Expires,
		Agreed: map[string][]string{}, Refused: map[string]string{}, Done: state.Results[r.ID] != nil}
	for _, refusal := range state.Refusals {
		if refusal.Body.Request == r.ID {
			s.Refused[refusal.By] = refusal.Body.Reason
		}
	}
	if inForce := state.Policies[r.Body.Policy]; inForce != nil {
		p := &inForce.Body.Policy
		s.Policy, s.Organizations = fmt.Sprintf("%s, revision %d", p.Name, p.Spec.Revision), p.Spec.Organizations
		if operation := p.FindOperation(r.Body.Operation); operation != nil {
			s.Kind, s.HTTP, s.GitHub = operation.Kind, operation.HTTP, operation.GitHub
			if operation.Kind == policy.Reshare {
				s.Holders = p.Spec.Groups
			}
		}
	}
	sealed := state.Envelopes[r.Body.Secret]
	s.Cautions = cautions(state, r, sealed)
	if sealed == nil || sealed.ID != r.Body.Envelope {
		return s
	}
	for _, g := range sealed.Body.Groups {
		for _, share := range g.Shares {
			if slices.ContainsFunc(state.Releases, func(release *vault.Record[vault.Release]) bool {
				return release.Body.Request == r.ID && strings.HasSuffix(release.By, "/"+share.Holder)
			}) {
				s.Agreed[g.Name] = append(s.Agreed[g.Name], share.Holder)
			}
		}
	}
	return s
}

// cautions are of everybody who has a part in a request: who does it, who holds
// shares, and for a reshare who will.
func cautions(state *vault.State, r *vault.Record[vault.Request], sealed *vault.Record[envelope.Envelope]) (list []string) {
	members := map[string]*vault.Enrolled{}
	add := func(member *vault.Enrolled) {
		if member != nil && member.Caution() != "" {
			members[member.ID()] = member
		}
	}
	add(state.Members[r.Body.Executor])
	policies := []string{r.Body.Policy}
	if sealed != nil {
		policies = append(policies, sealed.Body.Policy)
	}
	for _, digest := range policies {
		if p := state.Policies[digest]; p != nil {
			for _, g := range p.Body.Policy.Spec.Groups {
				for _, name := range g.Members {
					add(state.Holder(&p.Body, name))
				}
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(members)) {
		list = append(list, members[id].Caution())
	}
	return list
}

// Show checks a request as its holders do, and says what is wrong with it.
func Show(ctx context.Context, node *vault.Node, id string) (*Shown, error) {
	c, problem := Find(ctx, node, id)
	if c == nil {
		return nil, problem
	}
	s := shown(c.State, c.Request)
	if problem == nil {
		if offers := c.Offers(); len(offers) == 0 {
			problem = errors.New("the executor has not offered to do it")
		} else {
			problem = c.May(ctx, node.Signer.Name, offers[0])
		}
	}
	if problem != nil {
		s.Problem = problem.Error()
	}
	return &s, nil
}

// Overall is the state of a network in short.
type Overall struct {
	Ledgers []ledger.Head  `json:"ledgers"`
	Secrets map[string]int `json:"secrets,omitempty"`
	Open    []Shown        `json:"open,omitempty"`
	// Waiting are the IDs of open requests that lack the answer of who reads this.
	Waiting []string              `json:"waiting"`
	Trips   map[string]vault.Trip `json:"trips,omitempty"`
	Ignored []string              `json:"ignored,omitempty"`
}

// waits reports whether a request lacks somebody's answer: their group needs more shares,
// and neither they nor another device of theirs gave one. It can still be too early to
// approve it, or against the policy, which Show checks.
func waits(state *vault.State, r *vault.Record[vault.Request], s *Shown, self string) bool {
	sealed := state.Envelopes[r.Body.Secret]
	_, refused := s.Refused[self]
	_, stopped := s.Refused[s.Executor]
	if s.Done || refused || stopped || r.By == self || sealed == nil || sealed.ID != r.Body.Envelope {
		return false
	}
	quorum := state.Policies[sealed.Body.Policy]
	if quorum == nil {
		return false
	}
	_, name, _ := strings.Cut(self, "/")
	me := state.Holder(&quorum.Body, name)
	if me == nil || me.ID() != self || me.Suspended != "" {
		return false
	}
	return slices.ContainsFunc(sealed.Body.Groups, func(g envelope.SealedGroup) bool {
		return len(s.Agreed[g.Name]) < g.Need && slices.ContainsFunc(g.Shares, func(share envelope.SealedShare) bool { return share.Holder == name }) &&
			!slices.ContainsFunc(s.Agreed[g.Name], func(holder string) bool {
				other := state.Holder(&quorum.Body, holder)
				return holder == name || other != nil && other.Person != "" && other.Person == me.Person
			})
	})
}

// Overview checks every ledger, and sums up what they say.
func Overview(ctx context.Context, node *vault.Node) (*Overall, error) {
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	o := &Overall{Secrets: map[string]int{}, Waiting: []string{}, Trips: map[string]vault.Trip{}, Ignored: state.Ignored}
	if o.Ledgers, err = node.Heads(); err != nil {
		return nil, err
	}
	for name, sealed := range state.Envelopes {
		o.Secrets[name] = sealed.Body.Version
	}
	for id, trip := range state.Trips {
		o.Trips[id] = trip.Body
	}
	for _, id := range slices.Sorted(maps.Keys(state.Requests)) {
		if r := state.Requests[id]; state.Uses[id] == nil && node.Now().Before(r.Body.Expires) {
			s := shown(state, r)
			o.Open = append(o.Open, s)
			if waits(state, r, &s, node.Signer.Name) {
				o.Waiting = append(o.Waiting, id)
			}
		}
	}
	return o, nil
}
