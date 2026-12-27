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
	Ledgers []ledger.Head         `json:"ledgers"`
	Secrets map[string]int        `json:"secrets,omitempty"`
	Open    []Shown               `json:"open,omitempty"`
	Trips   map[string]vault.Trip `json:"trips,omitempty"`
	Ignored []string              `json:"ignored,omitempty"`
}

// Overview checks every ledger, and sums up what they say.
func Overview(ctx context.Context, node *vault.Node) (*Overall, error) {
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	o := &Overall{Secrets: map[string]int{}, Trips: map[string]vault.Trip{}, Ignored: state.Ignored}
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
			o.Open = append(o.Open, shown(state, r))
		}
	}
	return o, nil
}
