// Package executor is a vault in the cloud. It releases its own shares, proves
// what it is to observers, and does the operations that enough holders agreed
// to. It has a secret only while it does one, and never gives it out.
package executor

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	ststypes "github.com/aws/aws-sdk-go-v2/service/sts/types"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/holder"
	"github.com/flanksource/telltale/pkg/vault/observe"
)

// Vault is one that runs.
type Vault struct {
	Node    *vault.Node
	Machine attest.Machine
	Config  aws.Config
	// HTTP is for other vaults, and Outside for what operations call.
	HTTP    *http.Client
	Outside *http.Client
	// Witness cosigns ledgers, for the policies that name this vault.
	Witness http.Handler
	Log     *slog.Logger

	mu sync.Mutex
	// state is the latest that this vault read.
	state  *vault.State
	offers map[string]*offer
	outbox map[string]*holder.Share
	// syncing has one share at a time make this vault read the ledgers.
	syncing sync.Mutex
	// outcomes are results that no ledger has yet, by request. Only Step uses
	// them.
	outcomes map[string]*outcome
}

// offer is a key for one request, which only this process has. Quorum is whose
// shares it is for.
type offer struct {
	id     string
	key    *ecdh.PrivateKey
	quorum *vault.Policy
	shares map[string]envelope.Released
}

// Step looks at every open request once, and does what this vault can for it.
func (v *Vault) Step(ctx context.Context) error {
	state, err := v.Node.Sync(ctx)
	if err != nil {
		return err
	}
	v.know(state)
	var errs []error
	for _, id := range slices.Sorted(maps.Keys(state.Requests)) {
		var err error
		switch {
		case state.Uses[id] != nil:
			v.forget(state, id)
			err = v.settle(ctx, state, id)
		case !v.Node.Now().Before(state.Requests[id].Body.Expires):
			v.forget(state, id)
			delete(v.outcomes, id)
		default:
			err = v.advance(ctx, state, id)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("request %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

func (v *Vault) know(state *vault.State) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.state = state
}

func (v *Vault) known() *vault.State {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.state
}

// forget drops the keys and shares for a request.
func (v *Vault) forget(state *vault.State, id string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.offers, id)
	maps.DeleteFunc(v.outbox, func(offer string, _ *holder.Share) bool {
		made := state.Offers[offer]
		return made == nil || made.Body.Request == id
	})
}

func (v *Vault) advance(ctx context.Context, state *vault.State, id string) error {
	c, err := holder.Open(ctx, state, evidence{v.Node}, v.Node.Network, id, v.Node.Now())
	if errors.Is(err, holder.ErrWait) {
		return nil
	}
	if err != nil {
		if c == nil {
			v.Log.Info("ignore a request", "request", id, "reason", err)
			return nil
		}
		return v.refuse(ctx, c, err)
	}
	if c.Request.Body.Executor == v.Node.Signer.Name {
		if v.pending(id) == nil {
			return v.offer(ctx, c)
		}
		if err := v.act(ctx, c); err != nil || v.pending(id) == nil {
			// It was done just now, and needs no more shares.
			return err
		}
	}
	if v.holds(c) {
		return v.give(ctx, c)
	}
	return nil
}

func (v *Vault) holds(c *holder.Case) bool {
	_, name, _ := strings.Cut(v.Node.Signer.Name, "/")
	return slices.ContainsFunc(c.Quorum.Policy.Spec.Groups, func(g group) bool { return slices.Contains(g.Members, name) })
}

// errPassing is of what is no decision, and can go right the next time.
var errPassing = errors.New("try again")

// evidence is a node's, and tells its trouble from a decision.
type evidence struct{ *vault.Node }

func (e evidence) Recorded(ctx context.Context, where vault.Where) (time.Time, error) {
	at, err := e.Node.Recorded(ctx, where)
	if err != nil {
		err = fmt.Errorf("%w: %w", errPassing, err)
	}
	return at, err
}

// refuse records a refusal once, unless it can still change: with time, when
// something works again, or because a canary is cleared.
func (v *Vault) refuse(ctx context.Context, c *holder.Case, reason error) error {
	if errors.Is(reason, holder.ErrWait) {
		return nil
	}
	if errors.Is(reason, errPassing) {
		return reason
	}
	if (!v.holds(c) && c.Request.Body.Executor != v.Node.Signer.Name) || slices.ContainsFunc(c.State.Refusals, func(r *vault.Record[vault.Refusal]) bool {
		return r.By == v.Node.Signer.Name && r.Body.Request == c.Request.ID
	}) {
		return nil
	}
	for _, trip := range c.State.Trips {
		if trip.Body.Vault == v.Node.Signer.Name || trip.Body.Vault == c.Request.Body.Executor {
			v.Log.Info("wait until a canary is cleared", "request", c.Request.ID, "trip", trip.ID, "reason", reason)
			return nil
		}
	}
	v.Log.Info("refuse", "request", c.Request.ID, "reason", reason)
	if err := c.Refuse(ctx, v.Node, reason.Error()); err != nil {
		return err
	}
	// The state that this step has does not show it yet.
	c.State.Refusals = append(c.State.Refusals, &vault.Record[vault.Refusal]{By: v.Node.Signer.Name, Body: vault.Refusal{Request: c.Request.ID, Reason: reason.Error()}})
	return nil
}

func (v *Vault) pending(id string) *offer {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.offers[id]
}

func (v *Vault) offer(ctx context.Context, c *holder.Case) error {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	signKey, err := vault.Point(v.Node.Signer.Key.Public())
	if err != nil {
		return err
	}
	body := vault.Offer{Request: c.Request.ID, Key: key.PublicKey().Bytes()}
	if body.Document, err = v.Machine.Attest(ctx, attest.Claims{UserData: vault.OfferData(c.Request.ID, body.Key, signKey)}); err != nil {
		return err
	}
	signed, err := v.Node.State(ctx, vault.KindOffer, c.Audience(), body)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.offers == nil {
		v.offers = map[string]*offer{}
	}
	v.offers[c.Request.ID] = &offer{id: signed.ID(), key: key, quorum: c.Quorum, shares: map[string]envelope.Released{}}
	return nil
}

// give releases this vault's own share, once for each offer.
func (v *Vault) give(ctx context.Context, c *holder.Case) error {
	ids := c.Offers()
	if len(ids) == 0 {
		return nil
	}
	v.mu.Lock()
	share := v.outbox[ids[0]]
	v.mu.Unlock()
	if share == nil {
		if err := c.May(ctx, v.Node.Signer.Name, ids[0]); err != nil {
			return v.refuse(ctx, c, err)
		}
		member := c.State.Members[v.Node.Signer.Name]
		public, err := ecdh.P256().NewPublicKey(member.ShareKey)
		if err != nil {
			return err
		}
		key := &attest.KMSKey{Context: ctx, Client: kms.NewFromConfig(v.Config), ID: member.AWS.Key, Machine: v.Machine, Public: public}
		// What goes wrong after this is no decision.
		if share, err = c.Give(ctx, v.Node, key, ids[0]); errors.Is(err, holder.ErrWait) {
			return nil
		} else if err != nil {
			return err
		}
		v.mu.Lock()
		if v.outbox == nil {
			v.outbox = map[string]*holder.Share{}
		}
		v.outbox[ids[0]] = share
		v.mu.Unlock()
	}
	// The executor takes it as often as it comes.
	return c.Send(ctx, v.HTTP, share)
}

// act does the operation once a quorum of every group gave its shares.
func (v *Vault) act(ctx context.Context, c *holder.Case) error {
	o := v.pending(c.Request.ID)
	if c.State.Offers[o.id] == nil {
		return nil
	}
	if err := c.Executor(ctx, c.State.Offers[o.id]); err != nil {
		return v.refuse(ctx, c, err)
	}
	shares := v.quorum(ctx, c, o)
	if shares == nil {
		return nil
	}
	return v.do(ctx, c, o, shares)
}

// quorum picks shares that their holders recorded, and that the policy lets
// them give. A person counts once in a group, with whatever devices. It is nil
// until there are enough in every group.
func (v *Vault) quorum(ctx context.Context, c *holder.Case, o *offer) (chosen []envelope.Released) {
	v.mu.Lock()
	given := maps.Clone(o.shares)
	v.mu.Unlock()
	for _, g := range c.Quorum.Policy.Spec.Groups {
		people := map[string]bool{}
		count := 0
		for _, name := range g.Members {
			share, there := given[name]
			if !there || count == g.Need {
				continue
			}
			if err := v.accept(ctx, c, o, name, share); err != nil {
				v.Log.Info("leave out a share", "request", c.Request.ID, "holder", name, "reason", err)
				continue
			}
			if person := c.State.Holder(c.Quorum, name).Person; person != "" {
				if people[person] {
					continue
				}
				people[person] = true
			}
			chosen, count = append(chosen, share), count+1
		}
		if count < g.Need {
			return nil
		}
	}
	return chosen
}

func (v *Vault) accept(ctx context.Context, c *holder.Case, o *offer, name string, share envelope.Released) error {
	member := c.State.Holder(c.Quorum, name)
	if member == nil {
		return errors.New("it is not as it was when the policy was signed")
	}
	if !o.released(c.State, share) {
		return errors.New("no ledger has it")
	}
	return c.May(ctx, member.ID(), o.id)
}

// ServeHTTP answers observers and holders.
func (v *Vault) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "POST /v1/shares":
		var share holder.Share
		if err := read(w, r, &share, largestShare); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if status, err := v.take(r.Context(), share); err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "POST /add-checkpoint":
		if v.Witness == nil {
			http.NotFound(w, r)
			return
		}
		v.Witness.ServeHTTP(w, r)
	case "POST /v1/prove":
		var signed vault.Signed
		if err := read(w, r, &signed, 1<<20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		proof, err := v.prove(r.Context(), &signed)
		if err != nil {
			v.Log.Warn("no proof", "reason", err)
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(proof)
	default:
		http.NotFound(w, r)
	}
}

func read(w http.ResponseWriter, r *http.Request, into any, most int64) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, most))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, into)
}

// prove answers an observer: what runs here, in whose account, and credentials
// to look for itself.
func (v *Vault) prove(ctx context.Context, signed *vault.Signed) (*vault.Proof, error) {
	state, err := v.Node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	challenge, by, err := state.Challenge(signed, v.Node.Now())
	if err != nil {
		return nil, err
	}
	if challenge.Vault != v.Node.Signer.Name {
		return nil, fmt.Errorf("the challenge is for %s", challenge.Vault)
	}
	place := state.Members[v.Node.Signer.Name].AWS
	client := sts.NewFromConfig(v.Config)
	token, err := client.GetWebIdentityToken(ctx, &sts.GetWebIdentityTokenInput{Audience: []string{vault.Audience(by)}, SigningAlgorithm: aws.String("ES384"), DurationSeconds: aws.Int32(300),
		Tags: []ststypes.Tag{{Key: aws.String(attest.NonceTag), Value: aws.String(string(challenge.Nonce))}}})
	if err != nil {
		return nil, err
	}
	// The observer waits for its probe first, and may then have much to read. An
	// hour is the most that AWS gives to who has a role already.
	assumed, err := client.AssumeRole(ctx, &sts.AssumeRoleInput{RoleArn: &place.ObserverRole, RoleSessionName: aws.String(strings.ReplaceAll(by, "/", "@")), DurationSeconds: aws.Int32(int32(time.Hour.Seconds()))})
	if err != nil {
		return nil, err
	}
	signKey, err := vault.Point(v.Node.Signer.Key.Public())
	if err != nil {
		return nil, err
	}
	proof := &vault.Proof{Token: aws.ToString(token.WebIdentityToken)}
	if proof.Document, err = v.Machine.Attest(ctx, attest.Claims{Nonce: challenge.Nonce, UserData: vault.ProofData(*challenge, proof.Token, signKey)}); err != nil {
		return nil, err
	}
	given := assumed.Credentials
	proof.Credentials, err = observe.SealCredentials(challenge.Key, vault.Credentials{AccessKeyID: aws.ToString(given.AccessKeyId), SecretAccessKey: aws.ToString(given.SecretAccessKey), SessionToken: aws.ToString(given.SessionToken)})
	return proof, err
}
