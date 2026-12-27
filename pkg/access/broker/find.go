package broker

import (
	"context"
	"fmt"
	"net/http"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/proof"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Offers are the roles that a caller can ask for. Whether they get one also
// depends on the policy's rules, which need a reason and a duration to decide.
func (b *Broker) Offers(ctx context.Context, caller *identity.Caller) ([]access.Explanation, error) {
	policies, err := b.Policies(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the access policies: %w", err)
	}
	var offers []access.Explanation
	for i := range policies {
		if len(policies[i].Offers(caller)) == 0 {
			continue
		}
		roles, err := policies[i].Explain()
		if err != nil {
			return nil, fmt.Errorf("policy %s: %w", policies[i].Name, err)
		}
		if b.Opens != nil {
			for at := range roles {
				roles[at].Opens = b.Opens(&policies[i].Spec.Roles[at])
			}
		}
		offers = append(offers, roles...)
	}
	return offers, nil
}

// Find is a grant or request of the caller's own, also once it is over.
func (b *Broker) Find(ctx context.Context, caller *identity.Caller, id string) (*Grant, error) {
	return b.own(ctx, caller, id)
}

// Prove gives the device that a request to the broker comes from. address is the
// broker's own, and token the one that the request brings: empty only for one that
// asks the sign-in server for a token.
func (b *Broker) Prove(r *http.Request, address, token string) (device string, err error) {
	proven, err := proof.Check(r.Header.Values(proof.Header), proof.Request{Method: r.Method, URL: address + r.URL.EscapedPath(), Token: token}, b.Now())
	if err != nil {
		return "", refuse("%w", err)
	}
	return proven.Device, b.once(r.Context(), proven)
}

// once refuses a proof that has been used before.
func (b *Broker) once(ctx context.Context, p *proof.Proof) error {
	if _, err := b.Database.ExecContext(ctx, `DELETE FROM access_proofs WHERE expires < ?`, b.Now().Unix()); err != nil {
		return err
	}
	result, err := b.Database.ExecContext(ctx, `INSERT INTO access_proofs (device, id, expires) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, p.Device, p.ID, p.Expires.Unix())
	if err != nil {
		return err
	}
	if added, err := result.RowsAffected(); err != nil {
		return err
	} else if added == 0 {
		return refuse("the proof of the device has been used")
	}
	return nil
}
