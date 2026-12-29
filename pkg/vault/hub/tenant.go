package hub

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/hub/wire"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// tenant is an organization that uses the hub.
type tenant struct {
	who
	organization string
	member       vault.Member

	// following is held while the ledgers are read, which only one can.
	following sync.Mutex
	busy      atomic.Bool
	// saving is held while what is kept is written. gone is once the organization was
	// discarded, and nothing of it may be written again. directory has the copies.
	saving    sync.Mutex
	gone      bool
	directory string

	mu    sync.Mutex
	kept  kept
	node  *vault.Node
	state *vault.State
	// own is who takes part by the organization's own ledger, also while others are away.
	own *vault.State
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

// members is who takes part by the organization's own ledger.
func (t *tenant) members() *vault.State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.own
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

var errKey = errors.New("the hub's key")

// save writes what is kept of an organization, unless it was discarded meanwhile.
func (h *Hub) save(ctx context.Context, t *tenant, k kept) error {
	t.saving.Lock()
	defer t.saving.Unlock()
	if t.gone {
		return refuse(http.StatusNotFound, "%s is not here any more", t.ledger)
	}
	return h.store.keepTenant(ctx, k)
}

// open makes the hub's node at an organization, from what is kept of it.
func (h *Hub) open(ctx context.Context, k kept) (*tenant, error) {
	_, organization, err := ledger.ParseOrigin(k.ledger)
	if err != nil {
		return nil, err
	}
	der, err := h.options.Key.Decrypt(ctx, k.key)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errKey, err)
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
	t := &tenant{who: k.who, organization: organization, kept: k, tries: map[string]try{}, member: vault.Member{Organization: organization, Name: wire.HubName, Role: vault.RoleHub, SignKey: point}}
	folder := sha256.Sum256([]byte(k.ledger + "\n" + k.genesis))
	t.directory = filepath.Join(h.options.Directory, "copies", hex.EncodeToString(folder[:16]))
	if err := os.MkdirAll(t.directory, 0o700); err != nil {
		return nil, err
	}
	if t.node, err = vault.NewNode(vault.NodeOptions{Network: k.network, Signer: vault.Signer{Name: t.member.ID(), Key: key}, Directory: t.directory, Client: h.options.Client, Now: h.options.Now}); err != nil {
		return nil, err
	}
	// Until the ledgers can be read, only the administrators of the first entries are
	// known.
	t.state, err = vault.NewState(k.network, nil)
	t.own = t.state
	return t, err
}

// swap prepares the ledger of an organization for another network, if it runs here.
func (h *Hub) swap(of who, network *vault.Network) (set func(), err error) {
	if one := h.host(of.ledger); one != nil && one.genesis == of.genesis && one.failed == nil {
		return one.prepare(network)
	}
	return func() {}, nil
}

// connect lets an organization in. The hub's operator chose it by its first entry, or it
// runs here, and one of its administrators has to ask.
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
	if o == nil || o.Ledger.Origin != statement.Ledger {
		return nil, refuse(http.StatusBadRequest, "the network has no %s", statement.Ledger)
	}
	of := who{o.Ledger.Origin, o.Ledger.Genesis}
	network := &body.Network
	if one := h.host(of.ledger); one != nil && one.genesis == of.genesis {
		if network, err = one.connects(signed, network); err != nil {
			return nil, err
		}
	} else {
		if !slices.Contains(h.options.Organizations, of.genesis) {
			return nil, refuse(http.StatusForbidden, "this hub is not for %s: its operator has to add the digest of the ledger's first entry", statement.Ledger)
		}
		state, err := vault.NewState(network, nil)
		if err != nil {
			return nil, refuse(http.StatusBadRequest, "%w", err)
		}
		if _, _, err := state.Authenticate(organization, signed); err != nil {
			return nil, refuse(http.StatusForbidden, "%w", err)
		}
	}
	t, isNew, err := h.admitted(ctx, of, network, statement.At)
	if err != nil {
		return nil, err
	}
	connected := wire.Connected{Member: t.member}
	if isNew || h.host(of.ledger) != nil {
		return connected, nil
	}
	return connected, h.reconnect(ctx, t, network, statement.At)
}

// connects checks who connects a ledger that runs here by what is in it, and gives the
// network that the hub follows. One administrator alone can bring in no other
// organization or app, where several have to sign.
func (o *host) connects(signed *vault.Signed, asked *vault.Network) (*vault.Network, error) {
	keeper := o.now()
	if keeper == nil {
		return nil, refuse(http.StatusServiceUnavailable, "the ledger of %s does not answer now", o.organization)
	}
	state, err := keeper.Membership()
	if err != nil {
		return nil, err
	}
	if _, _, err := state.Authenticate(o.organization, signed); err != nil {
		return nil, refuse(http.StatusForbidden, "%w", err)
	}
	now := state.Complete(keeper.Network())
	next := state.Complete(asked)
	if same, err := alike(now, next); err != nil || same {
		return next, err
	}
	if has, need := state.Signed(o.organization, signed); has < need {
		return nil, refuse(http.StatusForbidden, "%d administrators have to sign another network: connect with the one that the ledger began with, and then change it", need)
	}
	if err := now.Becomes(next); err != nil {
		return nil, refuse(http.StatusForbidden, "%w", err)
	}
	return next, nil
}

func alike(a, b *vault.Network) (bool, error) {
	one, err := json.Marshal(a)
	if err != nil {
		return false, err
	}
	other, err := json.Marshal(b)
	return bytes.Equal(one, other), err
}

// admitted finds an organization that connected before, or lets it in.
func (h *Hub) admitted(ctx context.Context, of who, network *vault.Network, at time.Time) (t *tenant, isNew bool, err error) {
	h.hosting.Lock()
	defer h.hosting.Unlock()
	h.mu.Lock()
	t = h.tenants[of]
	h.mu.Unlock()
	if t != nil {
		return t, false, nil
	}
	if h.failed[of] != nil {
		return nil, false, refuse(http.StatusServiceUnavailable, "the hub cannot read its copy of %s, and its operator has to look", of.ledger)
	}
	one := h.host(of.ledger)
	if h.find(of.ledger) != nil || one != nil && one.genesis != of.genesis {
		return nil, false, refuse(http.StatusConflict, "another vault has the name of %s here", of.ledger)
	}
	if one == nil && !slices.Contains(h.options.Organizations, of.genesis) {
		return nil, false, refuse(http.StatusNotFound, "%s is not here any more", of.ledger)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, false, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, false, err
	}
	defer clear(der)
	k := kept{who: of, network: network, since: at}
	if k.key, err = h.options.Key.Encrypt(ctx, der); err != nil {
		return nil, false, err
	}
	set, err := h.swap(of, network)
	if err != nil {
		return nil, false, err
	}
	if t, err = h.open(ctx, k); err != nil {
		return nil, false, err
	}
	if err := h.save(ctx, t, k); err != nil {
		return nil, false, err
	}
	set()
	h.mu.Lock()
	h.tenants[of] = t
	h.mu.Unlock()
	h.options.Log.Info("connected", "ledger", of.ledger)
	return t, true, nil
}

// reconnect takes a network that knows of more changes of administrators, as long as
// the hub could not read any of them: whoever connected first may be one who left.
func (h *Hub) reconnect(ctx context.Context, t *tenant, network *vault.Network, at time.Time) error {
	t.mu.Lock()
	k := t.kept
	t.mu.Unlock()
	longer := func(k kept) bool {
		return !k.followed && len(network.Find(t.organization).Administrators) > len(k.network.Find(t.organization).Administrators)
	}
	if !longer(k) {
		return nil
	}
	t.following.Lock()
	defer t.following.Unlock()
	if k = t.kept; !longer(k) {
		return nil
	}
	k.network, k.announced, k.since = network, nil, at
	opened, err := h.open(ctx, k)
	if err != nil {
		return err
	}
	if err := h.save(ctx, t, k); err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.kept, t.node, t.state, t.own = k, opened.node, opened.state, opened.own
	return nil
}

// authenticate finds who signed what the hub is told, and that they may still say
// anything.
func (t *tenant) authenticate(signed *vault.Signed, now time.Time) (*said, error) {
	t.mu.Lock()
	state, followed := t.own, t.kept.followed
	t.mu.Unlock()
	statement, by, err := state.Authenticate(t.organization, signed)
	if err != nil {
		return nil, err
	}
	s := &said{Statement: statement, by: by, admin: state.Admin(by), member: state.Members[by]}
	if s.admin && !followed {
		return s, nil
	}
	switch {
	case s.admin:
	case s.member == nil:
		return nil, fmt.Errorf("nobody knows %s", by)
	case s.member.Suspended != "":
		return nil, fmt.Errorf("%s is suspended: %s", by, s.member.Suspended)
	}
	if err := state.Current(t.organization, now); err != nil {
		return nil, fmt.Errorf("whether %s may still speak for %s is unknown: %w", by, t.organization, err)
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
	set, err := h.swap(t.who, next)
	if err != nil {
		return err
	}
	if err := h.save(ctx, t, k); err != nil {
		return err
	}
	set()
	// What was read stays in force until it is read again, so that nobody who is
	// suspended is let in between.
	t.mu.Lock()
	t.kept, t.node = k, opened.node
	t.mu.Unlock()
	return h.store.dropDraft(ctx, t.who, signed.ID())
}

// admit lets those use the hub who are in the organization's ledger, and writes down who
// administers it, for who asks right after a restart.
func (h *Hub) admit(ctx context.Context, t *tenant, own *vault.State) error {
	k := t.kept
	if !k.followed {
		if err := h.store.markFollowed(ctx, k.who); err != nil {
			return err
		}
		k.followed = true
	}
	whole := own.Complete(k.network)
	digests := func(n *vault.Network) (all []string) {
		for _, entry := range n.Find(t.organization).Administrators {
			all = append(all, entry.Digest)
		}
		return all
	}
	if !slices.Equal(digests(whole), digests(k.network)) {
		k.network = whole
		if err := h.save(ctx, t, k); err != nil {
			return err
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.own, t.kept = own, k
	return nil
}

// follow reads the ledgers, forgets the drafts that are over, and tells people.
func (h *Hub) follow(ctx context.Context, t *tenant) error {
	t.following.Lock()
	defer t.following.Unlock()
	t.saving.Lock()
	gone := t.gone
	t.saving.Unlock()
	if gone {
		return nil
	}
	if err := t.node.FindEnrolment(ctx); err != nil {
		return err
	}
	own, err := t.node.Membership(ctx)
	if err != nil {
		return err
	}
	if err := h.admit(ctx, t, own); err != nil {
		return err
	}
	state, err := t.node.Sync(ctx)
	if err != nil {
		return err
	}
	// Somebody may have been recorded since. The hub must not say that they are in, and
	// then not know them.
	if own, err = state.Membership(t.organization, own); err != nil {
		return err
	}
	if err := h.admit(ctx, t, own); err != nil {
		return err
	}
	t.mu.Lock()
	t.state = state
	t.mu.Unlock()
	drafts, err := h.store.drafts(ctx, t.who)
	if err != nil {
		return err
	}
	var failed error
	for _, d := range drafts {
		if state.Took(d.signed.ID()) || state.Overtaken(&d.signed) || h.options.Now().Sub(d.at) > draftsLast {
			failed = errors.Join(failed, h.store.dropDraft(ctx, d.who, d.signed.ID()))
		}
	}
	return errors.Join(failed, h.tell(ctx, t, state))
}
