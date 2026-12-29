package executor

import (
	"context"
	"crypto/rsa"
	"errors"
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
	if c.Quorum.Policy.Spec.Threshold {
		return v.sign(ctx, c, o, shares)
	}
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

// ready reports whether an operation can be done now. With threshold, that takes a note
// which all of them signed and GitHub takes at this time. What can't be read is ready
// too, so that its result says what is wrong.
func (v *Vault) ready(c *holder.Case, o *offer, shares []envelope.Released) bool {
	if !c.Quorum.Policy.Spec.Threshold {
		return true
	}
	signing, err := c.Envelope.Body.Signing(o.key, []byte(o.id), shares)
	if err != nil {
		return true
	}
	note, err := v.note(c, signing)
	return note != nil || err != nil
}

// note is the latest one that all of the holders signed.
func (v *Vault) note(c *holder.Case, signing *envelope.Signing) (*github.Note, error) {
	usable, err := github.Usable(*c.Operation.GitHub, v.Node.Now())
	if err != nil {
		return nil, err
	}
	for i := range usable {
		if signing.Has(usable[i].Digest()) {
			return &usable[i], nil
		}
	}
	return nil, nil
}

// sign combines what holders signed, and does the one operation with that. This vault
// never has the key.
func (v *Vault) sign(ctx context.Context, c *holder.Case, o *offer, shares []envelope.Released) (any, error) {
	if c.Operation.Kind != policy.Issue {
		return nil, fmt.Errorf("holders can't sign for %s", c.Operation.Kind)
	}
	signing, err := c.Envelope.Body.Signing(o.key, []byte(o.id), shares)
	if err != nil {
		return nil, err
	}
	note, err := v.note(c, signing)
	if err != nil {
		return nil, err
	}
	if note == nil {
		return nil, errors.New("the holders signed nothing that GitHub takes at this time")
	}
	signature, err := signing.Signature(note.Digest())
	if err != nil {
		return nil, err
	}
	does := &github.Operation{GitHub: *c.Operation.GitHub}
	return does.Signed(ctx, operation.Use{Input: c.Request.Body.Input, HTTP: v.Outside, Now: v.Node.Now}, *note, signature)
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
	header := envelope.Header{Secret: name, Version: version, Policy: digest}
	if !inForce.Body.Policy.Spec.Threshold {
		return envelope.Seal(header, groups, secret)
	}
	key, err := operation.Use{Secret: secret}.PrivateKey()
	if err != nil {
		return nil, err
	}
	private, isRSA := key.(*rsa.PrivateKey)
	if !isRSA {
		return nil, errors.New("threshold needs an RSA key, as those of GitHub Apps are")
	}
	return envelope.SealKey(header, groups, private)
}
