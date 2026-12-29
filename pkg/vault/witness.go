package vault

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

var errUnseen = errors.New("its witnesses have not seen it")

func name(id string) string {
	_, short, _ := strings.Cut(id, "/")
	return short
}

// Quorum are the witnesses that a policy needs for the ledger of one of its
// organizations, as they were when it was signed.
// Only while they are still enrolled with those keys, and not suspended, do they
// count for how the ledgers are now.
func (s *State) Quorum(body *Policy, organization string, now bool) (quorum ledger.Quorum, needed bool) {
	w := body.Policy.Spec.Witnesses
	if w == nil {
		return quorum, false
	}
	quorum.Need = w.Need
	for _, name := range w.Members {
		member := s.pinned(body, name)
		if member == nil || !body.Policy.Witnesses(member.Organization, organization) {
			continue
		}
		if now {
			if current := s.Members[member.ID()]; current == nil || current.Suspended != "" || string(current.SignKey) != string(member.SignKey) {
				continue
			}
		}
		quorum.Keys = append(quorum.Keys, ledger.WitnessKey{Name: member.ID(), Point: member.SignKey})
	}
	return quorum, true
}

// Witnessed checks that the witnesses of a policy have seen the ledgers of its
// organizations as they are here, and just now.
func (s *State) Witnessed(body *Policy, now time.Time) error {
	for _, organization := range body.Policy.Spec.Organizations {
		quorum, needed := s.Quorum(body, organization, true)
		if !needed {
			return nil
		}
		if err := quorum.Current(ledger.Origin(s.Environment, organization), s.books[organization].Signed, now, Clocks); err != nil {
			return err
		}
	}
	return nil
}

// witnessed checks that the witnesses of a policy, if it has any, saw an entry when
// its ledger says that it was added. Their own time orders nothing: the ledger
// chooses which of their signatures somebody gets, so it could give everybody
// another one.
func (s *State) witnessed(where Where, body *Policy) error {
	quorum, needed := s.Quorum(body, where.Organization, false)
	if !needed {
		return nil
	}
	books := s.books[where.Organization]
	at, err := books.Witnessed(where.Index, quorum)
	if err != nil {
		return fmt.Errorf("%w: entry %d of %s: %w", errUnseen, where.Index, where.Organization, err)
	}
	if recorded := books.Entries[where.Index].Time(); at.Sub(recorded).Abs() > Clocks {
		return fmt.Errorf("entry %d of %s is dated %s, and its witnesses saw it at %s: record it again", where.Index, where.Organization, recorded.UTC().Format(time.RFC3339), at.UTC().Format(time.RFC3339))
	}
	return nil
}

// witness asks the witnesses of each statement's own policy about it.
func (s *State) witness(those []pending) {
	for i := range those {
		if body := s.policyOf(&those[i]); body != nil {
			those[i].unwitnessed = s.witnessed(those[i].where, body)
		}
	}
}

// policyOf is the policy that a statement is, or that an envelope is for. It is
// nothing for one that does not count anyhow, so nobody is asked about it.
func (s *State) policyOf(p *pending) *Policy {
	switch p.statement.Kind {
	case KindPolicy:
		var body Policy
		if json.Unmarshal(p.statement.Body, &body) != nil || s.CheckPolicy(&body) != nil || s.agreed(p.signed, body.Policy.Spec.Organizations, p.moment()) != nil {
			return nil
		}
		return &body
	case KindEnvelope:
		var body envelope.Envelope
		if json.Unmarshal(p.statement.Body, &body) != nil || s.Policies[body.Policy] == nil {
			return nil
		}
		return &s.Policies[body.Policy].Body
	}
	return nil
}

// Witness serves what cosigns the ledgers of the network with this node's key. It
// keeps what it signed in a directory, which has to stay.
func (n *Node) Witness(directory string) (http.Handler, error) {
	cosigner, err := ledger.NewCosigner(n.Signer.Name, n.Signer.Key, n.Now)
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, o := range n.Network.Organizations {
		keys = append(keys, o.Ledger.Key)
	}
	return ledger.NewWitness(cosigner, keys, filepath.Join(directory, "witnessed.jsonl"))
}

// Witnesses are the vaults that any policy names as its witnesses, for the
// keeper's ledger to ask. Entries are those of that ledger. It reads the others
// from memory alone, since they may be waiting for this one.
func (k *Keeper) Witnesses(entries []ledger.Entry) map[string]ledger.Asked {
	own, err := k.from(entries)
	if err != nil {
		return nil
	}
	states := []*State{own}
	for _, other := range k.others {
		if state := other.last.Load(); state != nil {
			states = append(states, state)
		}
	}
	witnesses := map[string]ledger.Asked{}
	for _, digest := range named(states) {
		for _, state := range states {
			enrolled := state.enrolled[digest]
			if enrolled == nil || enrolled.Role != RoleVault {
				continue
			}
			if member := state.Members[enrolled.ID()]; member.Suspended == "" {
				witnesses[member.ID()] = ledger.Asked{Point: member.SignKey, Submit: ledger.SubmitTo(k.options.Client, member.URL)}
			}
		}
	}
	return witnesses
}

// named are the digests of the members that policies have as witnesses.
func named(states []*State) (digests []string) {
	for _, state := range states {
		for _, p := range state.pending {
			var body Policy
			if p.statement.Kind != KindPolicy || json.Unmarshal(p.statement.Body, &body) != nil || body.Policy.Spec.Witnesses == nil {
				continue
			}
			for _, name := range body.Policy.Spec.Witnesses.Members {
				digests = append(digests, body.Members[name])
			}
		}
	}
	slices.Sort(digests)
	return slices.Compact(digests)
}
