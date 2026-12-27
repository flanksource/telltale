package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/holder"
)

const (
	// abandoned is after how long an operation that has no result is taken for
	// one that nobody is at any more.
	abandoned = 2 * time.Minute
	// largestResult is what still fits in an entry of a ledger.
	largestResult = 3 << 19
)

// outcome is the result of a request, which the ledger does not have yet. Offer
// is the one that it was done for.
type outcome struct {
	offer    string
	audience []string
	result   vault.Result
}

// do records that this vault uses the secret, and only then does the operation.
// It does that once at most, so if anything is in doubt it does not.
func (v *Vault) do(ctx context.Context, c *holder.Case, o *offer, shares []envelope.Released) error {
	id := c.Request.ID
	// A use that seems to have failed can be in the ledger all the same.
	known := &outcome{offer: o.id, audience: c.Audience(), result: vault.Result{Request: id, Error: "the vault could not make sure that the ledger has its use of the secret, so it was not done"}}
	if v.outcomes == nil {
		v.outcomes = map[string]*outcome{}
	}
	v.outcomes[id] = known
	if _, err := v.Node.State(ctx, vault.KindUse, c.Audience(), vault.Use{Request: id, Offer: o.id}); err != nil {
		return fmt.Errorf("record the use: %w", err)
	}
	state, err := v.Node.Sync(ctx)
	if err != nil {
		return fmt.Errorf("read the use: %w", err)
	}
	v.know(state)
	v.forget(state, id)
	use := state.Uses[id]
	if use == nil {
		return errors.New("the ledger took the use, and does not show it")
	}
	if use.Body.Offer != o.id {
		// Another process of this vault was first.
		delete(v.outcomes, id)
		return nil
	}
	known.result = v.outcome(ctx, c, o, shares)
	return v.settle(ctx, state, id)
}

func (v *Vault) outcome(ctx context.Context, c *holder.Case, o *offer, shares []envelope.Released) vault.Result {
	result := vault.Result{Request: c.Request.ID}
	answer, err := v.perform(ctx, c, o, shares)
	if err != nil {
		result.Error = err.Error()
		return result
	}
	text, err := json.Marshal(answer)
	if err == nil && len(text) > largestResult {
		err = fmt.Errorf("it has %d bytes, and a ledger takes %d", len(text), largestResult)
	}
	if err == nil {
		result.Sealed, err = envelope.SealTo(c.Request.Body.ResultKey, ResultInfo(c.Request.ID), text)
	}
	if err != nil {
		result.Error = "it was done, and the result cannot be given: " + err.Error()
	}
	return result
}

// settle records the result of what this vault used the secret for, until the
// ledger has it. If it stopped in between, it says so.
func (v *Vault) settle(ctx context.Context, state *vault.State, id string) error {
	use, known := state.Uses[id], v.outcomes[id]
	if use.By != v.Node.Signer.Name || state.Results[id] != nil {
		delete(v.outcomes, id)
		return nil
	}
	if known == nil || known.offer != use.Body.Offer {
		if v.Node.Now().Sub(use.At) < abandoned {
			return nil
		}
		known = &outcome{audience: state.Policies[state.Requests[id].Body.Policy].Body.Policy.Spec.Organizations,
			result: vault.Result{Request: id, Error: "the vault stopped before it gave a result: it may have been done, or not"}}
	}
	if _, err := v.Node.State(ctx, vault.KindResult, known.audience, known.result); err != nil {
		return fmt.Errorf("record the result: %w", err)
	}
	delete(v.outcomes, id)
	return nil
}

// ResultInfo binds a result to its request.
func ResultInfo(request string) []byte { return []byte("telltale vault result v1 " + request) }
