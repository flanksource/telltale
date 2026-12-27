package executor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/holder"
)

// largestShare is far more than one needs.
const largestShare = 64 << 10

// released reports whether the holder of a share recorded that it gave exactly
// this one for the offer.
func (o *offer) released(state *vault.State, share envelope.Released) bool {
	member, hash := state.Holder(o.quorum, share.Holder), vault.ShareHash(share)
	return member != nil && slices.ContainsFunc(state.Releases, func(r *vault.Record[vault.Release]) bool {
		return r.By == member.ID() && r.Body.Offer == o.id && r.Body.Share == hash
	})
}

func (o *offer) wants(name string) bool {
	return slices.ContainsFunc(o.quorum.Policy.Spec.Groups, func(g group) bool { return slices.Contains(g.Members, name) })
}

// take keeps a share that its holder recorded for an offer, unless it has one of
// that holder already. So there is at most one of each holder. A holder records
// its share just before it sends it, and this vault may not have read that yet.
func (v *Vault) take(ctx context.Context, share holder.Share) (status int, err error) {
	o := v.offered(share.Offer)
	if o == nil {
		return http.StatusNotFound, errors.New("there is no such offer")
	}
	name := share.Released.Holder
	if !o.wants(name) {
		return http.StatusForbidden, fmt.Errorf("%s holds no share for this", name)
	}
	if state := v.known(); state == nil || !o.released(state, share.Released) {
		if state, err = v.reread(ctx, func(state *vault.State) bool { return o.released(state, share.Released) }); err != nil {
			return http.StatusServiceUnavailable, err
		}
		if !o.released(state, share.Released) {
			return http.StatusForbidden, fmt.Errorf("no ledger says that %s gave this share", name)
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, there := o.shares[name]; !there {
		o.shares[name] = share.Released
	}
	return http.StatusNoContent, nil
}

func (v *Vault) offered(id string) *offer {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, o := range v.offers {
		if o.id == id {
			return o
		}
	}
	return nil
}

// reread reads the ledgers, unless somebody else just did and that is enough.
func (v *Vault) reread(ctx context.Context, enough func(*vault.State) bool) (*vault.State, error) {
	v.syncing.Lock()
	defer v.syncing.Unlock()
	if state := v.known(); state != nil && enough(state) {
		return state, nil
	}
	state, err := v.Node.Sync(ctx)
	if err == nil {
		v.know(state)
	}
	return state, err
}
