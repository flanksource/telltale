package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/hub/notify"
	"github.com/flanksource/telltale/pkg/vault/hub/outgoing"
	"github.com/flanksource/telltale/pkg/vault/hub/wire"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

const (
	// maxBody is how much a request can have. A network of many organizations fits.
	maxBody = 1 << 20
	// draftsLast is how long a draft waits for signatures.
	draftsLast = 14 * 24 * time.Hour
	// maxDrafts is how many of one organization can wait.
	maxDrafts = 200
	// maxDraftBytes is how large those can be together.
	maxDraftBytes = 8 << 20
	// maxAlerts is how many of one organization can wait.
	maxAlerts = 200
	// maxAlert is how large one can be.
	maxAlert = 16 << 10
)

// Options are what a hub is made of.
type Options struct {
	// Directory has the database and the copies of the ledgers.
	Directory string
	// Key protects the keys that the hub has at each organization.
	Key keeper.Keeper
	// Organizations are the digests of the first entries of the ledgers that may
	// use this hub. Whoever could connect any would have it reach any server.
	Organizations []string
	// Hosting has the hub run ledgers too. Those may use it as well.
	Hosting *Hosting
	// Client reaches ledgers and webhooks. Without one it reaches only the internet.
	Client *http.Client
	// Address checks where a webhook is.
	Address func(string) error
	// Push reaches the app of a device. Without it, only webhooks are told.
	Push notify.Sender
	// Interval is how often it reads the ledgers.
	Interval time.Duration
	Now      func() time.Time
	Log      *slog.Logger
}

// Hub follows the ledgers of organizations, and tells their people what waits for
// them. It approves nothing: no ledger takes a statement of its members.
type Hub struct {
	options Options
	store   *store
	boxes   *boxes
	// failed are organizations whose copies could not be opened, and why.
	failed map[who]error

	mu      sync.Mutex
	tenants map[who]*tenant
	// hostings are the ledgers that run here, by origin.
	hostings map[string]*host
	// hosting is held while a ledger or a tenant begins or ends. Whoever has it can wait
	// for the ledgers, which need mu.
	hosting sync.Mutex
	// sharing is held while a draft gets signatures, so that none is lost.
	sharing sync.Mutex
}

// New opens a hub with the organizations that connected before.
func New(ctx context.Context, options Options) (*Hub, error) {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Client == nil {
		options.Client = outgoing.Client()
	}
	if options.Address == nil {
		options.Address = outgoing.Check
	}
	if options.Interval <= 0 {
		options.Interval = 10 * time.Second
	}
	if options.Log == nil {
		options.Log = slog.New(slog.DiscardHandler)
	}
	if options.Key == nil {
		return nil, errors.New("a hub needs a key for what it keeps")
	}
	h := &Hub{options: options, boxes: newBoxes(options.Now), tenants: map[who]*tenant{}, hostings: map[string]*host{}, failed: map[who]error{}}
	if options.Hosting != nil {
		own := *options.Hosting
		if err := own.complete(); err != nil {
			return nil, err
		}
		reach := *options.Client
		if reach.Transport == nil {
			reach.Transport = http.DefaultTransport
		}
		reach.Transport = &near{hub: h, base: own.URL + wire.Hosted, next: reach.Transport}
		h.options.Hosting, h.options.Client = &own, &reach
	}
	database, err := openStore(ctx, filepath.Join(options.Directory, "hub.db"))
	if err != nil {
		return nil, err
	}
	h.store = database
	all, err := database.tenants(ctx)
	if err != nil {
		return nil, errors.Join(err, h.Close())
	}
	for _, k := range all {
		t, err := h.open(ctx, k)
		if errors.Is(err, errKey) {
			return nil, errors.Join(fmt.Errorf("%s: %w", k.ledger, err), h.Close())
		}
		if err != nil {
			// One organization's trouble is not that of the others.
			h.failed[k.who] = err
			options.Log.Error("open", "ledger", k.ledger, "error", err)
			continue
		}
		h.tenants[k.who] = t
	}
	hosted, err := database.hosts(ctx)
	if err != nil {
		return nil, errors.Join(err, h.Close())
	}
	if err := h.reopen(ctx, hosted); err != nil {
		return nil, errors.Join(err, h.Close())
	}
	return h, nil
}

// Close closes the database.
func (h *Hub) Close() error { return h.store.db.Close() }

// Run reads the ledgers and tells people until the context ends. Each organization goes
// on its own, so that one whose partner is slow holds up nobody else.
func (h *Hub) Run(ctx context.Context) {
	var reading sync.WaitGroup
	defer reading.Wait()
	begin := func(busy *atomic.Bool, origin string, do func(context.Context) error) {
		if !busy.CompareAndSwap(false, true) {
			return
		}
		reading.Go(func() {
			defer busy.Store(false)
			step, stop := context.WithTimeout(ctx, time.Minute)
			defer stop()
			if err := do(step); err != nil && ctx.Err() == nil {
				h.options.Log.Warn("follow", "ledger", origin, "error", err)
			}
		})
	}
	for {
		for _, t := range h.all() {
			begin(&t.busy, t.ledger, func(ctx context.Context) error { return h.follow(ctx, t) })
		}
		for _, one := range h.hosted() {
			begin(&one.busy, one.ledger, one.follow)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(h.options.Interval):
		}
	}
}

// reopen runs the ledgers that began before, several at once since each needs the key.
func (h *Hub) reopen(ctx context.Context, all []keptHost) error {
	turns, opening := make(chan struct{}, 16), sync.WaitGroup{}
	for _, k := range all {
		network := k.network
		if t := h.tenants[k.who]; t != nil {
			network = t.kept.network
		}
		turns <- struct{}{}
		opening.Go(func() {
			defer func() { <-turns }()
			one, err := h.openHost(ctx, k, network)
			if err != nil {
				h.options.Log.Error("open", "ledger", k.ledger, "error", err)
				one = &host{who: k.who, hub: h, account: k.account, at: k.at, confirmed: k.confirmed, failed: err}
			}
			h.mu.Lock()
			h.hostings[k.ledger] = one
			h.mu.Unlock()
		})
	}
	opening.Wait()
	return ctx.Err()
}

func (h *Hub) all() (all []*tenant) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, t := range h.tenants {
		all = append(all, t)
	}
	return all
}

func (h *Hub) find(origin string) *tenant {
	for _, t := range h.all() {
		if t.ledger == origin {
			return t
		}
	}
	return nil
}

// places are where the vaults of a name are. Whoever asks knows only that, and one for
// tests can be somebody else's.
func (h *Hub) places(r *http.Request, _ []byte) (any, error) {
	name := r.PathValue("organization")
	var found []join.Place
	for _, environment := range []ledger.Environment{ledger.Production, ledger.Test} {
		if t := h.find(ledger.Origin(environment, name)); t != nil {
			found = append(found, join.Place{Ledger: t.ledger, Genesis: t.genesis})
		}
	}
	if len(found) == 0 {
		return nil, refuse(http.StatusNotFound, "no organization %s is connected to this hub", name)
	}
	return found, nil
}

// Refusal is an error that whoever asked gets to read.
type Refusal struct {
	Status int
	Reason error
}

func (r *Refusal) Error() string { return r.Reason.Error() }
func (r *Refusal) Unwrap() error { return r.Reason }

func refuse(status int, format string, args ...any) error {
	return &Refusal{status, fmt.Errorf(format, args...)}
}

// ServeHTTP answers everybody. Who they are is in what they signed, or in the
// secret of a mailbox.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.routes().ServeHTTP(w, r) }

func (h *Hub) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("POST "+wire.Statements, h.Answer(h.statement))
	mux.HandleFunc("POST "+wire.Join, h.Answer(h.join))
	mux.HandleFunc("GET "+wire.Boxes+"/{id}/{number}", h.Answer(h.receive))
	mux.HandleFunc("PUT "+wire.Boxes+"/{id}/{number}", h.Answer(h.send))
	mux.HandleFunc("POST "+wire.Claims, h.Answer(h.claim))
	mux.HandleFunc("POST "+wire.Ledgers, h.Answer(h.begin))
	mux.HandleFunc(wire.Hosted, h.ledgers)
	mux.HandleFunc("GET "+wire.Places+"/{organization}", h.Answer(h.places))
	mux.HandleFunc("GET "+wire.Members+"/{digest}", h.Answer(h.enrolment))
	return mux
}

// Answer has a function answer requests in JSON. Whoever asks reads why only from a
// Refusal.
func (h *Hub) Answer(do func(*http.Request, []byte) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
		var answer any
		if err == nil {
			answer, err = do(r, body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err != nil {
			status := http.StatusInternalServerError
			var refused *Refusal
			var large *http.MaxBytesError
			switch {
			case errors.As(err, &refused):
				status = refused.Status
			case errors.As(err, &large):
				status = http.StatusRequestEntityTooLarge
			default:
				h.options.Log.Error("answer", "path", r.URL.Path, "error", err)
				err = errors.New("the hub failed, and its log says why")
			}
			answer = wire.Failure{Error: err.Error()}
			w.WriteHeader(status)
		}
		if answer == nil {
			answer = struct{}{}
		}
		if err := json.NewEncoder(w).Encode(answer); err != nil {
			h.options.Log.Debug("answer", "error", err)
		}
	}
}

// said is a statement of somebody whom the hub knows.
type said struct {
	*vault.Statement
	by     string
	admin  bool
	member *vault.Enrolled
}

func (h *Hub) statement(r *http.Request, body []byte) (any, error) {
	ctx := r.Context()
	var signed vault.Signed
	if err := json.Unmarshal(body, &signed); err != nil {
		return nil, refuse(http.StatusBadRequest, "that is not a signed statement")
	}
	statement, err := signed.Statement()
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "%w", err)
	}
	now := h.options.Now()
	if age := now.Sub(statement.At); age > vault.Clocks || age < -vault.Clocks {
		return nil, refuse(http.StatusForbidden, "the statement is not of now: check the clock")
	}
	if len(signed.Signatures) != 1 {
		return nil, refuse(http.StatusBadRequest, "one person signs what a hub is told")
	}
	if statement.Kind == vault.KindConnect {
		return h.connect(ctx, &signed, statement)
	}
	t := h.find(statement.Ledger)
	if t == nil {
		return nil, refuse(http.StatusForbidden, "%s is not connected to this hub", statement.Ledger)
	}
	s, err := t.authenticate(&signed, now)
	if err != nil {
		return nil, refuse(http.StatusForbidden, "%w", err)
	}
	// Only now, so that nobody unknown can fill the database.
	if first, err := h.store.first(ctx, signed.ID(), statement.At, now.Add(-2*vault.Clocks)); err != nil {
		return nil, err
	} else if !first {
		return nil, refuse(http.StatusConflict, "the hub has heard that before")
	}
	return h.take(ctx, t, s)
}

func read[T any](s *said) (body T, err error) {
	if err := s.Read(s.Kind, &body); err != nil {
		return body, refuse(http.StatusBadRequest, "%w", err)
	}
	return body, nil
}

func (h *Hub) take(ctx context.Context, t *tenant, s *said) (any, error) {
	switch s.Kind {
	case vault.KindFetch:
		return h.fetch(ctx, t, s)
	case vault.KindDraft:
		return h.share(ctx, t, s)
	case vault.KindInvite:
		invite, err := read[wire.Invite](s)
		if err != nil {
			return nil, err
		}
		return h.boxes.open(t.ledger, invite)
	case vault.KindAddress:
		address, err := read[wire.Address](s)
		switch {
		case err != nil:
			return nil, err
		case s.member == nil || s.member.Role != vault.RoleDevice:
			return nil, refuse(http.StatusForbidden, "%s is not a device", s.by)
		case !notify.IsToken(address.Token):
			return nil, refuse(http.StatusBadRequest, "that is not a token of Apple's")
		}
		return nil, h.store.put(ctx, t.who, addresses, s.by, address.Token, s.At)
	case vault.KindWatch:
		return nil, h.watch(ctx, t, s)
	case vault.KindWebhook:
		webhook, err := read[wire.Webhook](s)
		if err != nil {
			return nil, err
		}
		if webhook.URL != "" {
			if err := h.options.Address(webhook.URL); err != nil {
				return nil, refuse(http.StatusBadRequest, "%w", err)
			}
		}
		return nil, h.store.put(ctx, t.who, webhooks, t.organization, webhook.URL, s.At)
	case vault.KindAlert:
		return nil, h.alert(ctx, t, s)
	}
	return nil, refuse(http.StatusBadRequest, "a %s is not for a hub", s.Kind)
}

func (h *Hub) watch(ctx context.Context, t *tenant, s *said) error {
	watch, err := read[wire.Watch](s)
	if err != nil {
		return err
	}
	if watch.Device != "" {
		device := t.members().Members[watch.Device]
		if device == nil || device.Role != vault.RoleDevice || device.Organization != t.organization || device.Suspended != "" {
			return refuse(http.StatusBadRequest, "%s is not a device of %s", watch.Device, t.organization)
		}
	}
	return h.store.put(ctx, t.who, watches, s.by, watch.Device, s.At)
}

func (h *Hub) alert(ctx context.Context, t *tenant, s *said) error {
	alert, err := read[wire.Alert](s)
	switch {
	case err != nil:
		return err
	case s.member == nil || s.member.Role != vault.RoleRequester:
		return refuse(http.StatusForbidden, "%s does not ask for things, as an access broker does", s.by)
	case alert.Grant == "" || len(alert.People) == 0:
		return refuse(http.StatusBadRequest, "an alert needs a grant and people")
	}
	waiting, err := h.store.alerts(ctx, t.who, h.options.Now().Add(-alertsLast))
	if err != nil {
		return err
	}
	if len(waiting) >= maxAlerts || len(s.Body) > maxAlert {
		return refuse(http.StatusTooManyRequests, "%d alerts wait already, and one has %d bytes at most", len(waiting), maxAlert)
	}
	return h.store.keepAlert(ctx, t.who, s.by+" "+alert.Grant, s.Body, s.At)
}

// fetch gives an administrator the drafts that their organization has to sign, or
// that are its own.
func (h *Hub) fetch(ctx context.Context, t *tenant, s *said) (any, error) {
	if _, err := read[wire.Fetch](s); err != nil {
		return nil, err
	}
	fetched := wire.Fetched{Network: t.announcement()}
	if !s.admin {
		return fetched, nil
	}
	waiting, err := h.waiting(ctx, t)
	for _, d := range waiting {
		fetched.Drafts = append(fetched.Drafts, d.signed)
	}
	return fetched, err
}

// waiting are the drafts that concern an organization.
func (h *Hub) waiting(ctx context.Context, t *tenant) ([]draft, error) {
	var of []who
	for _, o := range t.trusted().Organizations {
		of = append(of, who{o.Ledger.Origin, o.Ledger.Genesis})
	}
	all, err := h.store.drafts(ctx, of...)
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(d draft) bool { return !t.concerns(&d) })
	for i := range all {
		all[i].signed.Signatures = t.living(&all[i])
	}
	return all, nil
}

// living are the signatures of those who are still administrators. Those of the
// organization whose ledger it is for come first, as the ledger needs them.
func (t *tenant) living(d *draft) []vault.Signature {
	state := t.now()
	return d.ordered(slices.DeleteFunc(slices.Clone(d.signed.Signatures), func(s vault.Signature) bool { return !state.Admin(s.By) }))
}

func (d *draft) ordered(signatures []vault.Signature) []vault.Signature {
	_, organization, _ := ledger.ParseOrigin(d.ledger)
	foreign := func(s vault.Signature) int {
		if (vault.Signer{Name: s.By}).Organization() == organization {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(signatures, func(a, b vault.Signature) int { return foreign(a) - foreign(b) })
	return signatures
}

// share keeps a draft, or adds signatures to it. Every signature is checked by what
// the ledgers say, so a draft has none that will not count.
func (h *Hub) share(ctx context.Context, t *tenant, s *said) (any, error) {
	shared, err := read[wire.Draft](s)
	if err != nil {
		return nil, err
	}
	if !s.admin {
		return nil, refuse(http.StatusForbidden, "%s is not an administrator", s.by)
	}
	statement, err := shared.Signed.Statement()
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "%w", err)
	}
	started := h.options.Now()
	d := draft{who: t.known(statement.Ledger), signed: vault.Signed{Payload: shared.Signed.Payload}, at: started}
	h.sharing.Lock()
	defer h.sharing.Unlock()
	all, err := h.store.drafts(ctx, d.who)
	if err != nil {
		return nil, err
	}
	count, size := 0, len(d.signed.Payload)
	for _, other := range all {
		count++
		size += len(other.signed.Payload)
		if other.signed.ID() == d.signed.ID() {
			d.signed.Signatures, d.at = other.signed.Signatures, other.at
		}
	}
	d.signed.Signatures = t.living(&d)
	for _, signature := range shared.Signed.Signatures {
		if !slices.ContainsFunc(d.signed.Signatures, func(known vault.Signature) bool { return known.By == signature.By }) {
			d.signed.Signatures = append(d.signed.Signatures, signature)
		}
	}
	d.signed.Signatures = d.ordered(d.signed.Signatures)
	if err := t.admits(&d); err != nil {
		return nil, refuse(http.StatusForbidden, "%w", err)
	}
	if d.at.Equal(started) && (count >= maxDrafts || size > maxDraftBytes) {
		return nil, refuse(http.StatusTooManyRequests, "%d drafts of %s wait already", count, d.ledger)
	}
	if statement.Kind == vault.KindNetwork && t.now().Enough(&d.signed) == nil {
		return wire.Draft{Signed: d.signed}, h.change(ctx, t, &d.signed)
	}
	return wire.Draft{Signed: d.signed}, h.store.keepDraft(ctx, d)
}

// enrolment tells whoever has the digest of a newcomer how far they are. Only they and
// who invited them can know that digest, since it covers the keys.
func (h *Hub) enrolment(r *http.Request, _ []byte) (any, error) {
	t := h.find(r.URL.Query().Get("ledger"))
	if t == nil {
		return nil, refuse(http.StatusNotFound, "that ledger is not connected to this hub")
	}
	digest, state := r.PathValue("digest"), t.now()
	_, need := state.Administrators(t.organization)
	done := wire.Enrolment{Signed: state.Enrolment(digest), Has: need, Need: need, Administrators: state.Complete(t.trusted()).Find(t.organization).Administrators}
	if is := state.Administration(t.organization); is.Find(digest) != nil {
		var err error
		if done.Signed, err = state.Appointed(t.organization); err != nil {
			return nil, err
		}
	}
	if done.Signed != nil {
		return done, nil
	}
	drafts, err := h.waiting(r.Context(), t)
	if err != nil {
		return nil, err
	}
	for _, d := range drafts {
		statement, err := d.signed.Statement()
		if err != nil {
			return nil, err
		}
		var member vault.Member
		var next vault.Administrators
		switch {
		case statement.Kind == vault.KindMember && statement.Read(vault.KindMember, &member) == nil:
			if own, err := member.Digest(); err != nil || own != digest {
				continue
			}
		case statement.Kind == vault.KindAdministrators && statement.Read(vault.KindAdministrators, &next) == nil:
			if next.Find(digest) == nil {
				continue
			}
		default:
			continue
		}
		has, _ := state.Signed(t.organization, &d.signed)
		return wire.Enrolment{Has: has, Need: need}, nil
	}
	return wire.Enrolment{Need: need}, nil
}

// known is an organization as the tenant's network has it.
func (t *tenant) known(origin string) who {
	_, name, err := ledger.ParseOrigin(origin)
	if err != nil {
		return who{}
	}
	if o := t.trusted().Find(name); o != nil && o.Ledger.Origin == origin {
		return who{o.Ledger.Origin, o.Ledger.Genesis}
	}
	return who{}
}

// admits checks a draft with all of its signatures.
func (t *tenant) admits(d *draft) error {
	if d.who == (who{}) {
		return errors.New("the draft is for a ledger that is not in your network")
	}
	state := t.now()
	_, organization, err := ledger.ParseOrigin(d.ledger)
	if err != nil {
		return err
	}
	if _, _, err := state.Authenticate(organization, &d.signed); err != nil {
		return err
	}
	for _, signature := range d.signed.Signatures {
		if !state.Admin(signature.By) {
			return fmt.Errorf("%s is not an administrator", signature.By)
		}
	}
	if state.Took(d.signed.ID()) {
		return errors.New("that is recorded already")
	}
	if !t.concerns(d) {
		return fmt.Errorf("%s has nothing to say about that", t.organization)
	}
	return nil
}

// concerns reports whether a draft is of the organization, or needs it.
func (t *tenant) concerns(d *draft) bool {
	if d.who == t.who {
		return true
	}
	if t.known(d.ledger) != d.who {
		return false
	}
	signers, err := t.now().Signers(&d.signed)
	return err == nil && slices.Contains(signers, t.organization)
}
