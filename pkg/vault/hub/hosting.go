package hub

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault/hub/wire"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

const (
	// ticketsLast is how long somebody has to begin a vault with their phone.
	ticketsLast = 10 * time.Minute
	// maxTickets is how many an account gets in an hour.
	maxTickets = 20
	// discardable is how long an account can throw away a vault that it did not
	// confirm. After that only an administrator could.
	discardable = time.Hour
	// checkpointsLast is how old the word of a hosted ledger can be. Whoever reads it
	// takes up to vault.Clocks.
	checkpointsLast = 2 * time.Minute
)

// Hosting has the hub run ledgers for people who sign up. The first entry of each is
// theirs: the hub has only the key that the ledger itself signs with.
type Hosting struct {
	// URL is the hub's own address, which the ledgers are under.
	URL string `json:"url"`
	// Production lets people begin ledgers that are not for tests.
	Production bool `json:"production,omitempty"`
	// Total is how many ledgers the hub runs at most. Zero is 500.
	Total int `json:"total,omitempty"`
	// Reserved are names that nobody gets, such as those of organizations that the
	// operator chose and that have not connected yet.
	Reserved []string `json:"reserved,omitempty"`
	// Vaults is how many an account can have, Entries how many a ledger can, and Bytes
	// how large they can be together. All of it is in memory. Zero is 3, 1,000 and 5 MB.
	Vaults  int   `json:"vaults,omitempty"`
	Entries int   `json:"entries,omitempty"`
	Bytes   int64 `json:"bytes,omitempty"`
}

func (o *Hosting) complete() error {
	u, err := url.Parse(o.URL)
	if err != nil {
		return fmt.Errorf("hosting: %w", err)
	}
	if u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || o.Production) || u.Scheme+"://"+u.Host != o.URL {
		return fmt.Errorf("hosting: url is https and a host alone, such as https://hub.example.com, not %q", o.URL)
	}
	if o.Total < 0 || o.Vaults < 0 || o.Entries < 0 || o.Bytes < 0 {
		return errors.New("hosting: total, vaults, entries and bytes cannot be less than zero")
	}
	if o.Total == 0 {
		o.Total = 500
	}
	if o.Vaults == 0 {
		o.Vaults = 3
	}
	if o.Entries == 0 {
		o.Entries = 1000
	}
	if o.Bytes == 0 {
		o.Bytes = 5 << 20
	}
	return nil
}

// names are those of organizations that sign up. Capital letters could pass for others.
var names = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$`)

// Ticket lets one phone begin one vault.
type Ticket struct {
	Ticket string
	Until  time.Time
}

// Stage is how far a vault is.
type Stage string

const (
	Reserved Stage = "reserved"
	// Claimed is once a phone has the code, and Begun once its ledger runs.
	Claimed Stage = "claimed"
	Begun   Stage = "begun"
	// Confirmed is once the account said that it was their phone.
	Confirmed Stage = "confirmed"
)

// Vault is one of an account's.
type Vault struct {
	Organization string
	Environment  ledger.Environment
	State        Stage
	// Genesis is the digest of the first entry, and Mark what a page and a phone show
	// of it for somebody to compare. Both are empty until it begins.
	Genesis, Mark string
	At            time.Time
}

// ticket is what is kept of one. Whoever reads the database cannot use it.
type ticket struct {
	id, account, ledger string
	claimant            string
	seed                []byte
	// key is the public half of what the seed makes.
	key         string
	made, until time.Time
}

func digestOf(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func (h *Hub) hosts() error {
	if h.options.Hosting == nil {
		return refuse(http.StatusNotFound, "this hub hosts no ledgers")
	}
	return nil
}

// Reserve gives an account a ticket for a name, in place of any that it had for that.
func (h *Hub) Reserve(ctx context.Context, account, organization string, environment ledger.Environment) (*Ticket, error) {
	if err := h.hosts(); err != nil {
		return nil, err
	}
	if account == "" {
		return nil, errors.New("a ticket is for an account")
	}
	if !names.MatchString(organization) {
		return nil, refuse(http.StatusBadRequest, "a name has 3 to 40 lower-case letters, digits and hyphens, and no hyphen at either end")
	}
	if environment != ledger.Test && !h.options.Hosting.Production {
		return nil, refuse(http.StatusForbidden, "vaults for production are not open yet")
	}
	origin := ledger.Origin(environment, organization)
	if _, _, err := ledger.ParseOrigin(origin); err != nil {
		return nil, refuse(http.StatusBadRequest, "%w", err)
	}
	h.hosting.Lock()
	defer h.hosting.Unlock()
	now := h.options.Now()
	if err := h.store.forgetTickets(ctx, now.Add(-time.Hour)); err != nil {
		return nil, err
	}
	all, err := h.store.tickets(ctx)
	if err != nil {
		return nil, err
	}
	if slices.Contains(h.options.Hosting.Reserved, organization) || h.find(origin) != nil || h.host(origin) != nil || slices.ContainsFunc(all, func(t ticket) bool { return t.ledger == origin && t.account != account && now.Before(t.until) }) {
		return nil, refuse(http.StatusConflict, "%s is taken", organization)
	}
	if err := h.room(account); err != nil {
		return nil, err
	}
	recent := 0
	for _, t := range all {
		if t.account != account {
			continue
		}
		recent++
		if t.ledger == origin && now.Before(t.until) {
			t.until = now
			if err := h.store.keepTicket(ctx, t); err != nil {
				return nil, err
			}
		}
	}
	if recent >= maxTickets {
		return nil, refuse(http.StatusTooManyRequests, "that were %d codes: wait an hour", recent)
	}
	given := &Ticket{Ticket: rand.Text(), Until: now.Add(ticketsLast)}
	return given, h.store.keepTicket(ctx, ticket{id: digestOf(given.Ticket), account: account, ledger: origin, made: now, until: given.Until})
}

func (h *Hub) room(account string) error {
	count, all := 0, h.hosted()
	if len(all) >= h.options.Hosting.Total {
		return refuse(http.StatusServiceUnavailable, "this hub has no room for more vaults now")
	}
	for _, one := range all {
		if one.account == account {
			count++
		}
	}
	if count >= h.options.Hosting.Vaults {
		return refuse(http.StatusForbidden, "an account can have %d vaults", h.options.Hosting.Vaults)
	}
	return nil
}

// ticket finds the one of a phone, which it is for from the first time on. The lock is
// held.
func (h *Hub) ticket(ctx context.Context, c wire.Claim) (*ticket, error) {
	if len(c.Claimant) < 20 || len(c.Claimant) > 100 || len(c.Ticket) > 100 {
		return nil, refuse(http.StatusBadRequest, "whoever claims a code needs a secret of their own")
	}
	t, err := h.store.ticket(ctx, digestOf(c.Ticket))
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, refuse(http.StatusNotFound, "this code is over: take a new one from the page")
	}
	if t.claimant != "" && subtle.ConstantTimeCompare([]byte(t.claimant), []byte(digestOf(c.Claimant))) != 1 {
		return nil, refuse(http.StatusForbidden, "somebody else used this code: take a new one from the page")
	}
	return t, nil
}

// claim gives a phone what the hub adds to its vault: the ledger's address and key.
func (h *Hub) claim(r *http.Request, body []byte) (any, error) {
	if err := h.hosts(); err != nil {
		return nil, err
	}
	var c wire.Claim
	if err := json.Unmarshal(body, &c); err != nil {
		return nil, refuse(http.StatusBadRequest, "that is not a code")
	}
	h.hosting.Lock()
	defer h.hosting.Unlock()
	ctx := r.Context()
	t, err := h.ticket(ctx, c)
	if err != nil {
		return nil, err
	}
	if !h.options.Now().Before(t.until) {
		return nil, refuse(http.StatusNotFound, "this code is over: take a new one from the page")
	}
	if t.claimant == "" {
		seed := ledger.NewSeed()
		defer clear(seed)
		if t.key, err = ledger.Key(t.ledger, seed); err != nil {
			return nil, err
		}
		if t.seed, err = h.options.Key.Encrypt(ctx, seed); err != nil {
			return nil, err
		}
		t.claimant = digestOf(c.Claimant)
		if err := h.store.keepTicket(ctx, *t); err != nil {
			return nil, err
		}
	}
	return h.claimed(t)
}

func (h *Hub) claimed(t *ticket) (*wire.Claimed, error) {
	environment, organization, err := ledger.ParseOrigin(t.ledger)
	return &wire.Claimed{Organization: organization, Environment: environment, Ledger: t.ledger, Key: t.key, URL: h.options.Hosting.URL + pathOf(t.ledger)}, err
}

// pathOf is where a hosted ledger answers.
func pathOf(origin string) string {
	return wire.Hosted + strings.TrimPrefix(origin, "telltale-vault/")
}

// begin starts a ledger with exactly the entry that a phone made. The same one again
// changes nothing, for a phone that did not hear the answer.
func (h *Hub) begin(r *http.Request, body []byte) (any, error) {
	if err := h.hosts(); err != nil {
		return nil, err
	}
	var b wire.Begin
	if err := json.Unmarshal(body, &b); err != nil {
		return nil, refuse(http.StatusBadRequest, "that does not begin a vault: %w", err)
	}
	h.hosting.Lock()
	defer h.hosting.Unlock()
	ctx := r.Context()
	t, err := h.ticket(ctx, b.Claim)
	if err != nil {
		return nil, err
	}
	if t.claimant == "" {
		return nil, refuse(http.StatusConflict, "claim the code first")
	}
	if len(b.Network.Organizations) != 1 {
		return nil, refuse(http.StatusBadRequest, "a vault begins with one organization, and can add others later")
	}
	o := b.Network.Organizations[0]
	is, err := h.claimed(t)
	if err != nil {
		return nil, err
	}
	if o.Ledger.Origin != is.Ledger || o.Ledger.Key != is.Key || o.URL != is.URL || len(o.Administrators) > 0 {
		return nil, refuse(http.StatusBadRequest, "that is not the ledger that this code is for")
	}
	if one := h.host(t.ledger); one != nil {
		if one.genesis != o.Ledger.Genesis || one.account != t.account {
			return nil, refuse(http.StatusConflict, "%s began with another first entry", is.Organization)
		}
		return nil, nil
	}
	now := h.options.Now()
	if !now.Before(t.until) {
		return nil, refuse(http.StatusNotFound, "this code is over: take a new one from the page")
	}
	if h.find(t.ledger) != nil {
		return nil, refuse(http.StatusConflict, "%s is taken", is.Organization)
	}
	if err := b.Network.Validate(); err != nil {
		return nil, refuse(http.StatusBadRequest, "%w", err)
	}
	if !slices.Equal(o.First.Audience, []string{is.Organization}) {
		return nil, refuse(http.StatusBadRequest, "the first entry is for %s alone to read", is.Organization)
	}
	if err := h.room(t.account); err != nil {
		return nil, err
	}
	k := keptHost{who: who{t.ledger, o.Ledger.Genesis}, account: t.account, network: &b.Network, seed: t.seed, at: now}
	one, err := h.openHost(ctx, k, k.network)
	if err != nil {
		return nil, err
	}
	if err := h.store.keepHost(ctx, k); err != nil {
		return nil, errors.Join(err, one.remove())
	}
	h.mu.Lock()
	h.hostings[t.ledger] = one
	h.mu.Unlock()
	h.options.Log.Info("begun", "ledger", t.ledger)
	return nil, nil
}

// Vaults are those of an account, with those that nobody finished yet.
func (h *Hub) Vaults(ctx context.Context, account string) (vaults []Vault, err error) {
	if err := h.hosts(); err != nil {
		return nil, err
	}
	h.hosting.Lock()
	defer h.hosting.Unlock()
	add := func(origin string, v Vault) error {
		var err error
		v.Environment, v.Organization, err = ledger.ParseOrigin(origin)
		vaults = append(vaults, v)
		return err
	}
	for origin, one := range h.hosted() {
		if one.account != account {
			continue
		}
		v := Vault{State: Begun, Genesis: one.genesis, Mark: join.Mark(one.genesis), At: one.at}
		if one.confirmed {
			v.State = Confirmed
		}
		if err := add(origin, v); err != nil {
			return nil, err
		}
	}
	all, err := h.store.tickets(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range all {
		if t.account != account || h.host(t.ledger) != nil || !h.options.Now().Before(t.until) {
			continue
		}
		v := Vault{State: Reserved, At: t.made}
		if t.claimant != "" {
			v.State = Claimed
		}
		if err := add(t.ledger, v); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(vaults, func(a, b Vault) int { return a.At.Compare(b.At) })
	return vaults, nil
}

// own finds an account's vault by its first entry, so that nobody answers for another
// one than they saw. The lock is held.
func (h *Hub) own(account, genesis string) (*host, error) {
	if err := h.hosts(); err != nil {
		return nil, err
	}
	for _, one := range h.hosted() {
		if one.account == account && one.genesis == genesis {
			return one, nil
		}
	}
	return nil, refuse(http.StatusNotFound, "you have no such vault")
}

// Confirm is an account's word that its own phone began a vault.
func (h *Hub) Confirm(ctx context.Context, account, genesis string) error {
	h.hosting.Lock()
	defer h.hosting.Unlock()
	one, err := h.own(account, genesis)
	if err != nil {
		return err
	}
	if err := h.store.confirmHost(ctx, one.who); err != nil {
		return err
	}
	one.confirmed = true
	return nil
}

// Discard throws a vault away that somebody else's phone began. An account does not own
// a vault, so that is only for a new one that it did not confirm.
func (h *Hub) Discard(ctx context.Context, account, genesis string) error {
	// Half of this would bring the vault back, so whoever asked cannot end it.
	ctx = context.WithoutCancel(ctx)
	one, t, err := h.forget(ctx, account, genesis)
	if err != nil {
		return err
	}
	if t != nil {
		t.following.Lock()
		defer t.following.Unlock()
		if err := os.RemoveAll(t.directory); err != nil {
			return err
		}
	}
	h.options.Log.Info("discarded", "ledger", one.ledger)
	return one.remove()
}

// forget takes a vault out of the database and of what runs, but leaves its files.
func (h *Hub) forget(ctx context.Context, account, genesis string) (*host, *tenant, error) {
	h.hosting.Lock()
	defer h.hosting.Unlock()
	one, err := h.own(account, genesis)
	if err != nil {
		return nil, nil, err
	}
	if one.confirmed || h.options.Now().Sub(one.at) > discardable {
		return nil, nil, refuse(http.StatusForbidden, "only an administrator can end this vault now")
	}
	h.mu.Lock()
	t := h.tenants[one.who]
	h.mu.Unlock()
	if t != nil {
		t.saving.Lock()
		defer t.saving.Unlock()
	}
	if err := h.store.dropHost(ctx, one.who); err != nil {
		return nil, nil, err
	}
	if t != nil {
		t.gone = true
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.tenants, one.who)
	delete(h.hostings, one.ledger)
	return one, t, nil
}
