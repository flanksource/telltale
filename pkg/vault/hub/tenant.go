package hub

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/hub/wire"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Name is that of every hub in its organization.
const Name = "hub"

// tenant is an organization that uses the hub.
type tenant struct {
	who
	organization string
	member       vault.Member

	// following is held while the ledgers are read, which only one can.
	following sync.Mutex

	mu    sync.Mutex
	kept  kept
	node  *vault.Node
	state *vault.State
	// tries counts what could not be sent, for how long to wait.
	tries map[string]try
}

type try struct {
	count int
	next  time.Time
}

func (t *tenant) now() *vault.State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}

func (t *tenant) trusted() *vault.Network {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.kept.network
}

func (t *tenant) announcement() *vault.Signed {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.kept.announced
}

// open makes the hub's node at an organization, from what is kept of it.
func (h *Hub) open(ctx context.Context, k kept) (*tenant, error) {
	_, organization, err := ledger.ParseOrigin(k.ledger)
	if err != nil {
		return nil, err
	}
	der, err := h.options.Key.Decrypt(ctx, k.key)
	if err != nil {
		return nil, fmt.Errorf("the hub's key: %w", err)
	}
	defer clear(der)
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("the hub's key is a %T", parsed)
	}
	point, err := vault.Point(key.Public())
	if err != nil {
		return nil, err
	}
	t := &tenant{who: k.who, organization: organization, kept: k, tries: map[string]try{}, member: vault.Member{Organization: organization, Name: Name, Role: vault.RoleHub, SignKey: point}}
	folder := sha256.Sum256([]byte(k.ledger + "\n" + k.genesis))
	directory := filepath.Join(h.options.Directory, "copies", hex.EncodeToString(folder[:16]))
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}
	if t.node, err = vault.NewNode(vault.NodeOptions{Network: k.network, Signer: vault.Signer{Name: t.member.ID(), Key: key}, Directory: directory, Client: h.options.Client, Now: h.options.Now}); err != nil {
		return nil, err
	}
	// Until the ledgers can be read, only the administrators of the first entries are
	// known.
	t.state, err = vault.NewState(k.network, nil)
	return t, err
}

// connect lets an organization in. The hub's operator chose it by its first entry,
// and one of the administrators in that has to ask.
func (h *Hub) connect(ctx context.Context, signed *vault.Signed, statement *vault.Statement) (any, error) {
	var body wire.Connect
	if err := statement.Read(vault.KindConnect, &body); err != nil {
		return nil, refuse(http.StatusBadRequest, "%w", err)
	}
	_, organization, err := ledger.ParseOrigin(statement.Ledger)
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "%w", err)
	}
	if err := body.Network.Validate(); err != nil {
		return nil, refuse(http.StatusBadRequest, "the network: %w", err)
	}
	o := body.Network.Find(organization)
	if o == nil || o.Ledger.Origin != statement.Ledger || !slices.Contains(h.options.Organizations, o.Ledger.Genesis) {
		return nil, refuse(http.StatusForbidden, "this hub is not for %s: its operator has to add the digest of the ledger's first entry", statement.Ledger)
	}
	state, err := vault.NewState(&body.Network, nil)
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "%w", err)
	}
	if _, _, err := state.Authenticate(organization, signed); err != nil {
		return nil, refuse(http.StatusForbidden, "%w", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	of := who{o.Ledger.Origin, o.Ledger.Genesis}
	if t := h.tenants[of]; t != nil {
		return wire.Connected{Member: t.member}, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	defer clear(der)
	k := kept{who: of, network: &body.Network, since: statement.At}
	if k.key, err = h.options.Key.Encrypt(ctx, der); err != nil {
		return nil, err
	}
	t, err := h.open(ctx, k)
	if err != nil {
		return nil, err
	}
	if err := h.store.keepTenant(ctx, k); err != nil {
		return nil, err
	}
	h.tenants[of] = t
	h.options.Log.Info("connected", "ledger", of.ledger)
	return wire.Connected{Member: t.member}, nil
}

// authenticate finds who signed what the hub is told, and that they may still say
// anything.
func (t *tenant) authenticate(signed *vault.Signed, now time.Time) (*said, error) {
	state := t.now()
	statement, by, err := state.Authenticate(t.organization, signed)
	if err != nil {
		return nil, err
	}
	s := &said{Statement: statement, by: by, admin: state.Admin(by), member: state.Members[by]}
	if s.admin {
		return s, nil
	}
	switch {
	case s.member == nil:
		return nil, fmt.Errorf("nobody knows %s", by)
	case s.member.Suspended != "":
		return nil, fmt.Errorf("%s is suspended: %s", by, s.member.Suspended)
	}
	if err := state.Current(t.organization, now); err != nil {
		return nil, fmt.Errorf("whether %s is suspended is unknown: %w", by, err)
	}
	return s, nil
}

// change takes a network that enough administrators signed.
func (h *Hub) change(ctx context.Context, t *tenant, signed *vault.Signed) error {
	t.following.Lock()
	defer t.following.Unlock()
	next, at, err := t.now().NextNetwork(t.organization, signed, t.kept.since)
	if err != nil {
		return refuse(http.StatusForbidden, "%w", err)
	}
	k := t.kept
	k.network, k.announced, k.since = next, signed, at
	opened, err := h.open(ctx, k)
	if err != nil {
		return err
	}
	if err := h.store.keepTenant(ctx, k); err != nil {
		return err
	}
	// What was read stays in force until it is read again, so that nobody who is
	// suspended is let in between.
	t.mu.Lock()
	t.kept, t.node = k, opened.node
	t.mu.Unlock()
	return h.store.dropDraft(ctx, t.who, signed.ID())
}

// follow reads the ledgers, forgets the drafts that are over, and tells people.
func (h *Hub) follow(ctx context.Context, t *tenant) error {
	t.following.Lock()
	defer t.following.Unlock()
	if err := t.node.FindEnrolment(ctx); err != nil {
		return err
	}
	state, err := t.node.Sync(ctx)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.state = state
	t.mu.Unlock()
	drafts, err := h.store.drafts(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, d := range drafts {
		if d.who == t.who && (state.Took(d.signed.ID()) || h.options.Now().Sub(d.at) > draftsLast) {
			failed = errors.Join(failed, h.store.dropDraft(ctx, d.who, d.signed.ID()))
		}
	}
	return errors.Join(failed, h.tell(ctx, t, state))
}
