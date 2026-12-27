package broker

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/intercept"
)

// changeable is a grant as transform.grant has it. Its minutes are those of
// context.minutes in Cedar.
type changeable struct {
	Minutes int64             `json:"minutes"`
	Access  credential.Access `json:"access"`
	Reason  string            `json:"reason"`
}

// transform has the policy's transform.grant change what is asked for, and then
// the role's. Each can only make it smaller.
func (b *Broker) transform(ctx context.Context, policy *access.AccessPolicy, role *access.Role, g *Grant) error {
	for _, transform := range []*access.Transform{policy.Spec.Transform, role.Transform} {
		if transform == nil || transform.Grant == "" {
			continue
		}
		if b.Transform == nil {
			return refuse("nothing here can evaluate transform.grant")
		}
		given := changeable{Minutes: int64(g.Duration / time.Minute), Access: g.Access, Reason: g.Reason}
		variables := map[string]jsontext.Value{}
		var err error
		if variables["caller"], err = intercept.Caller(g.Requester); err != nil {
			return err
		}
		if variables["grant"], err = json.Marshal(given); err != nil {
			return err
		}
		if variables["role"], err = json.Marshal(map[string]any{"name": role.Name, "approval": role.Approval, "privileged": role.Privileged, "emergency": role.Emergency}); err != nil {
			return err
		}
		value, err := b.Transform(ctx, transform.Grant, variables)
		if err != nil {
			return refuse("transform.grant: %w", err)
		}
		var made changeable
		if err := json.Unmarshal(value, &made, json.RejectUnknownMembers(true)); err != nil {
			return refuse("transform.grant gives something else than a grant")
		}
		switch {
		case made.Minutes > given.Minutes:
			return refuse("transform.grant makes it longer")
		case made.Reason != given.Reason:
			return refuse("transform.grant changes the reason that somebody gave")
		case made.Access != given.Access && (!made.Access.Proxied() || !slices.Contains(role.Access, made.Access)):
			return refuse("transform.grant changes access to %q, and can only choose a proxy of the role", made.Access)
		}
		if made.Minutes != given.Minutes {
			g.Duration = time.Duration(made.Minutes) * time.Minute
		}
		g.Access = made.Access
	}
	return nil
}
