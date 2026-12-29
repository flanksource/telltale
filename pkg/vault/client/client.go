// Package client is what people and jobs do with a vault network: administer it,
// keep secrets in it, ask for operations and approve them.
package client

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/executor"
	"github.com/flanksource/telltale/pkg/vault/holder"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Begin is an organization that starts, with the first entry of its ledger, for others to
// add to their network.
type Begin struct {
	Environment ledger.Environment
	Genesis     vault.Genesis
	// Seed is of the ledger's key. Whoever has another run the ledger gets only its Key.
	Seed []byte
	Key  string
	URL  string
	Now  time.Time
}

// Make gives what a network has to know of it.
func (b Begin) Make() (*vault.Organization, error) {
	origin := ledger.Origin(b.Environment, b.Genesis.Organization)
	key := b.Key
	if key == "" {
		var err error
		if key, err = ledger.Key(origin, b.Seed); err != nil {
			return nil, err
		}
	}
	signed, err := vault.NewSigned(vault.KindGenesis, origin, b.Now, nil, b.Genesis)
	if err != nil {
		return nil, err
	}
	content, err := json.Marshal(signed)
	if err != nil {
		return nil, err
	}
	first := ledger.NewEntry([]string{b.Genesis.Organization}, content)
	o := &vault.Organization{Ledger: ledger.Trust{Origin: origin, Key: key, Genesis: first.Digest}, URL: b.URL, First: first}
	return o, (&vault.Network{Organizations: []vault.Organization{*o}}).Validate()
}

// Draft is a statement that others may have to sign before it is recorded.
type Draft struct {
	Signed vault.Signed `json:"signed"`
}

func draft(node *vault.Node, kind vault.Kind, audience []string, body any) (*Draft, error) {
	signed, err := vault.NewSigned(kind, node.Origin(), node.Now(), audience, body)
	if err != nil {
		return nil, err
	}
	d := &Draft{Signed: *signed}
	return d, d.Signed.Sign(node.Signer)
}

// Record adds a draft to the ledger of who runs the node, once enough signed. It
// fails if the statement does not count there, and says why. Witnesses get a
// while to see it, since a ledger does not hear of a new one at once.
func (d *Draft) Record(ctx context.Context, node *vault.Node) error {
	if err := node.Record(ctx, &d.Signed); err != nil {
		return err
	}
	state, err := node.Sync(ctx)
	for tries := 0; err == nil && state.Unseen[d.Signed.ID()] && tries < 15; tries++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
		state, err = node.Sync(ctx)
	}
	if err != nil {
		return fmt.Errorf("it was recorded, but whether it counts is unknown: %w", err)
	}
	if reason := state.Refused[d.Signed.ID()]; reason != "" {
		return fmt.Errorf("it was recorded, and does not count: %s", reason)
	}
	// What has a wrong signature is ignored without its ID.
	if !state.Took(d.Signed.ID()) && !state.Unseen[d.Signed.ID()] {
		return errors.New("it was recorded, and does not count")
	}
	return nil
}

// Enrol drafts a member, whom every organization can see.
func Enrol(node *vault.Node, member vault.Member) (*Draft, error) {
	return draft(node, vault.KindMember, node.Network.Everybody(), member)
}

// Suspend takes a member out at once, until it is enrolled again.
func Suspend(ctx context.Context, node *vault.Node, member, reason string) error {
	d, err := draft(node, vault.KindSuspend, node.Network.Everybody(), vault.Suspend{Member: member, Reason: reason})
	if err != nil {
		return err
	}
	if err := d.Record(ctx, node); err != nil {
		return err
	}
	state, err := node.Sync(ctx)
	if err != nil {
		return err
	}
	for _, p := range state.InForce {
		if err := state.Witnessed(&p.Body, node.Now()); err != nil && slices.Contains(p.Body.Policy.Spec.Organizations, node.Signer.Organization()) {
			return fmt.Errorf("%s is suspended, but the witnesses of policy %s have not seen that yet, and do not keep others from being shown a ledger without it: %w", member, p.Body.Policy.Name, err)
		}
	}
	return nil
}

// Administration is a change of who administers an organization.
type Administration struct {
	// Add is somebody who agreed to it. Somebody of that name is replaced.
	Add *vault.Administrator
	// Remove is the name of one who no longer does.
	Remove string
	// Need is how many people have to sign from then on. Zero leaves it as it is.
	Need   int
	Reason string
}

// Administer drafts another list of administrators, for as many of those of now to
// sign as the organization needs.
func Administer(ctx context.Context, node *vault.Node, change Administration) (*Draft, error) {
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	next, err := change.Next(state, node.Signer)
	if err != nil {
		return nil, err
	}
	return draft(node, vault.KindAdministrators, node.Network.Everybody(), next)
}

// Next is the list that the change makes, for an administrator to look at first.
func (change Administration) Next(state *vault.State, signer vault.Signer) (*vault.Administrators, error) {
	organization := signer.Organization()
	if change.Remove != "" && organization+"/"+change.Remove == signer.Name {
		// Nobody lets them read any more whether that was recorded.
		return nil, errors.New("another administrator has to remove you")
	}
	if change.Add != nil && organization+"/"+change.Add.Name == signer.Name {
		return nil, errors.New("a new key of yours needs another name: add it, and then remove this one with it")
	}
	next := state.Administration(organization)
	next.Revision++
	next.Reason = change.Reason
	if change.Need != 0 {
		next.Need = change.Need
	}
	without := func(name string) bool {
		before := len(next.Admins)
		next.Admins = slices.DeleteFunc(next.Admins, func(a vault.Administrator) bool { return a.Name == name })
		return len(next.Admins) < before
	}
	if change.Remove != "" && !without(change.Remove) {
		return nil, fmt.Errorf("%s is not an administrator of %s", change.Remove, organization)
	}
	if change.Add != nil {
		without(change.Add.Name)
		next.Admins = append(next.Admins, *change.Add)
	}
	return &next, state.CheckAdministrators(organization, &next)
}

// Apply drafts a policy with its members as they are now. Administrators of each
// of its organizations sign it, and of those that share its secrets until now.
func Apply(ctx context.Context, node *vault.Node, p *policy.VaultPolicy) (*Draft, error) {
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	body := vault.Policy{Policy: *p}
	if body.Members, err = state.Pins(p); err != nil {
		return nil, err
	}
	if err := state.CheckPolicy(&body); err != nil {
		return nil, err
	}
	return draft(node, vault.KindPolicy, state.Owners(p), body)
}

// Put seals a secret here and drafts the envelope, for as many administrators to
// sign as the organization needs. The secret itself goes nowhere.
func Put(ctx context.Context, node *vault.Node, name string, secret []byte) (*Draft, error) {
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	version := 1
	if current := state.Envelopes[name]; current != nil {
		version = current.Body.Version + 1
	}
	sealed, err := executor.Seal(state, name, version, secret)
	if err != nil {
		return nil, err
	}
	return draft(node, vault.KindEnvelope, state.InForce[name].Body.Policy.Spec.Organizations, sealed)
}

// Clear drafts the end of a trip. Administrators of every affected organization
// sign it.
func Clear(ctx context.Context, node *vault.Node, trip, reason string) (*Draft, error) {
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	if state.Trips[trip] == nil {
		return nil, fmt.Errorf("there is no trip %s that is not cleared", trip)
	}
	return draft(node, vault.KindClear, state.Affected(state.Trips[trip].Body.Vault), vault.Clear{Trip: trip, Reason: reason})
}

// Wish is what somebody asks for.
type Wish struct {
	Secret    string
	Operation string
	Input     map[string]any
	Reason    string
	// Executor is organization/name. Without one it is the policy's first.
	Executor string
}

// Asked is a request, and the key that only who asked can read its result with.
type Asked struct {
	ID      string
	Key     *ecdh.PrivateKey
	Expires time.Time
}

// Ask records a request. Its content is what others approve.
func Ask(ctx context.Context, node *vault.Node, wish Wish) (*Asked, error) {
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	inForce, sealed := state.InForce[wish.Secret], state.Envelopes[wish.Secret]
	if inForce == nil || sealed == nil {
		return nil, fmt.Errorf("there is no secret %s", wish.Secret)
	}
	p := &inForce.Body.Policy
	operation := p.FindOperation(wish.Operation)
	if operation == nil {
		return nil, fmt.Errorf("the policy has no operation %s", wish.Operation)
	}
	digest, err := p.Digest()
	if err != nil {
		return nil, err
	}
	if wish.Executor == "" {
		quorum := &state.Policies[sealed.Body.Policy].Body
		if member := state.Holder(quorum, quorum.Policy.Spec.Executors.Members[0]); member != nil {
			wish.Executor = member.ID()
		}
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	expires := node.Now().Add(holder.Window(operation)).UTC().Truncate(time.Second)
	signed, err := node.State(ctx, vault.KindRequest, p.Spec.Organizations, vault.Request{
		Secret: wish.Secret, Envelope: sealed.ID, Policy: digest, Operation: wish.Operation, Input: wish.Input, Reason: wish.Reason, Executor: wish.Executor,
		ResultKey: key.PublicKey().Bytes(), Expires: expires,
	})
	if err != nil {
		return nil, err
	}
	return &Asked{ID: signed.ID(), Key: key, Expires: expires}, nil
}

// ErrNoResult is when there is none yet.
var ErrNoResult = errors.New("there is no result yet")

// Result reads what came of a request.
func Result(ctx context.Context, node *vault.Node, asked *Asked) ([]byte, error) {
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	if state.Requests[asked.ID] == nil {
		return nil, fmt.Errorf("the ledger has no request %s", asked.ID)
	}
	result := state.Results[asked.ID]
	if result == nil {
		var reasons []string
		for _, refusal := range state.Refusals {
			if refusal.Body.Request != asked.ID {
				continue
			}
			if refusal.By == state.Requests[asked.ID].Body.Executor {
				// Others can make up for a holder, and nobody for the executor.
				return nil, fmt.Errorf("refused by %s: %s", refusal.By, refusal.Body.Reason)
			}
			reasons = append(reasons, refusal.By+": "+refusal.Body.Reason)
		}
		if len(reasons) == 0 {
			return nil, ErrNoResult
		}
		slices.Sort(reasons)
		return nil, fmt.Errorf("%w, and it was refused by %s", ErrNoResult, strings.Join(reasons, "; "))
	}
	if result.Body.Error != "" {
		return nil, errors.New(result.Body.Error)
	}
	return envelope.OpenWith(asked.Key, executor.ResultInfo(asked.ID), result.Body.Sealed)
}

// Find opens a request as a holder sees it, with why it cannot be approved now.
func Find(ctx context.Context, node *vault.Node, id string) (*holder.Case, error) {
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	return holder.Open(ctx, state, node, node.Network, id, node.Now())
}

// Approve checks everything on this device, and then gives its share.
func Approve(ctx context.Context, node *vault.Node, client *http.Client, key ecdh.KeyExchanger, id string) error {
	c, err := Find(ctx, node, id)
	if err != nil {
		return err
	}
	offers := c.Offers()
	if len(offers) == 0 {
		return fmt.Errorf("%w: %s has not offered to do it", holder.ErrWait, c.Request.Body.Executor)
	}
	share, err := c.Give(ctx, node, key, offers[0])
	if err != nil {
		return err
	}
	return c.Send(ctx, client, share)
}

// Refuse records that a holder does not agree.
func Refuse(ctx context.Context, node *vault.Node, id, reason string) error {
	c, err := Find(ctx, node, id)
	if c == nil {
		return err
	}
	return c.Refuse(ctx, node, reason)
}

// ChangeNetwork drafts another network for the organization's own people, which
// a hub gives them once enough administrators signed. It is in no ledger.
func ChangeNetwork(node *vault.Node, next *vault.Network) (*Draft, error) {
	if err := node.Network.Becomes(next); err != nil {
		return nil, err
	}
	return draft(node, vault.KindNetwork, nil, next)
}
