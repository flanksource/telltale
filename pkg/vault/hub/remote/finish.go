package remote

import (
	"context"
	"fmt"
	"strings"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Outcome is what came of a draft.
type Outcome struct {
	ID string `json:"id"`
	// Waits is why it does not count yet, or empty.
	Waits string `json:"waits,omitempty"`
}

// Finish shares a draft, and records it here once it has every signature. The hub
// records nothing: whoever does has to see that the ledger took it as it is.
func (h Hub) Finish(ctx context.Context, signed *vault.Signed) (*Outcome, error) {
	signed, err := h.Share(ctx, signed)
	if err != nil {
		return nil, err
	}
	statement, err := signed.Statement()
	if err != nil {
		return nil, err
	}
	state, err := h.Node.Sync(ctx)
	if err != nil {
		return nil, fmt.Errorf("the draft is shared, and the ledgers cannot be read: %w", err)
	}
	if err := state.Genuine(signed); err != nil {
		return nil, fmt.Errorf("the hub has a draft that does not hold, so nothing was recorded: %w", err)
	}
	o := &Outcome{ID: signed.ID()}
	if err := state.Enough(signed); err != nil {
		o.Waits = err.Error()
		return o, nil
	}
	if statement.Kind == vault.KindNetwork {
		return o, nil
	}
	if _, organization, _ := ledger.ParseOrigin(statement.Ledger); organization != h.Node.Signer.Organization() {
		o.Waits = fmt.Sprintf("everybody signed, and %s has to record it: telltale vault record %s", organization, o.ID[:12])
		return o, nil
	}
	return o, (&client.Draft{Signed: *signed}).Record(ctx, h.Node)
}

// Find gives a waiting draft by the start of its ID.
func (h Hub) Find(ctx context.Context, start string) (*vault.Signed, error) {
	fetched, err := h.Fetch(ctx)
	if err != nil {
		return nil, err
	}
	var found *vault.Signed
	for i := range fetched.Drafts {
		if strings.HasPrefix(fetched.Drafts[i].ID(), start) {
			if found != nil {
				return nil, fmt.Errorf("several drafts begin with %s", start)
			}
			found = &fetched.Drafts[i]
		}
	}
	if found == nil {
		return nil, fmt.Errorf("no draft that waits begins with %s", start)
	}
	return found, nil
}
