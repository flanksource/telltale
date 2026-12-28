package executor

import (
	"context"
	"fmt"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/holder"
	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/operation/call"
	"github.com/flanksource/telltale/pkg/vault/operation/github"
	"github.com/flanksource/telltale/pkg/vault/operation/sign"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

type group = policy.Group

// perform rebuilds the secret, does the one operation, and clears it. What it
// gives back or reports never has the secret in it.
func (v *Vault) perform(ctx context.Context, c *holder.Case, o *offer, shares []envelope.Released) (any, error) {
	secret, err := c.Envelope.Body.Open(o.key, []byte(o.id), shares)
	if err != nil {
		return nil, err
	}
	defer clear(secret)
	var does operation.Operation
	switch c.Operation.Kind {
	case policy.Sign:
		does = &sign.Operation{}
	case policy.SignBatch:
		does = &sign.Batch{}
	case policy.Issue:
		does = &github.Operation{GitHub: *c.Operation.GitHub}
	case policy.Call:
		does = &call.Operation{HTTP: *c.Operation.HTTP}
	case policy.Reshare:
		does = &reshare{vault: v, about: c}
	default:
		return nil, fmt.Errorf("this vault cannot do %s", c.Operation.Kind)
	}
	return operation.Do(ctx, does, operation.Use{Secret: secret, Input: c.Request.Body.Input, HTTP: v.Outside, Now: v.Node.Now})
}

// Reshared is the result of reshare.
type Reshared struct {
	Version int `json:"version"`
}

// reshare splits the secret again, for the members of the policy in force. Only a
// vault can do that, so it is no kind of its own.
type reshare struct {
	vault *Vault
	about *holder.Case
}

func (r *reshare) Validate() error            { return nil }
func (r *reshare) Kind() policy.OperationKind { return policy.Reshare }

func (r *reshare) Do(ctx context.Context, use operation.Use) (any, error) {
	sealed, err := Seal(r.about.State, r.about.Request.Body.Secret, r.about.Envelope.Body.Version+1, use.Secret)
	if err != nil {
		return nil, err
	}
	if _, err = r.vault.Node.State(ctx, vault.KindEnvelope, r.about.Policy.Policy.Spec.Organizations, sealed); err != nil {
		return nil, err
	}
	return &Reshared{Version: sealed.Version}, nil
}

// Seal splits a secret for the policy that is in force for it.
func Seal(state *vault.State, name string, version int, secret []byte) (*envelope.Envelope, error) {
	inForce := state.InForce[name]
	if inForce == nil {
		return nil, fmt.Errorf("no policy is for secret %s", name)
	}
	digest, err := inForce.Body.Policy.Digest()
	if err != nil {
		return nil, err
	}
	var groups []envelope.Group
	for _, g := range inForce.Body.Policy.Spec.Groups {
		sealed := envelope.Group{Name: g.Name, Need: g.Need}
		for _, name := range g.Members {
			member := state.Holder(&inForce.Body, name)
			if member == nil {
				return nil, fmt.Errorf("%s is not as it was when the policy was signed", name)
			}
			if member.Suspended != "" {
				return nil, fmt.Errorf("%s is suspended: %s", member.ID(), member.Suspended)
			}
			sealed.Members = append(sealed.Members, envelope.Member{Name: name, Key: member.ShareKey})
		}
		groups = append(groups, sealed)
	}
	return envelope.Seal(envelope.Header{Secret: name, Version: version, Policy: digest}, groups, secret)
}
