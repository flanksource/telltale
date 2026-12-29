package vault

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// remembered is how long a keeper relies on its copy of another ledger before it
// looks again.
const remembered = 5 * time.Second

// unknown is the same for a name that is not in the copy. It could be a new
// administrator, or anybody who wants to keep this ledger busy.
const unknown = time.Second

// Keeper decides who may add to an organization's ledger, and who may read it.
// For readers of other organizations it follows their ledgers, since only those
// say who is suspended.
type Keeper struct {
	options KeeperOptions
	name    string
	origin  string
	others  map[string]*neighbour

	mu   sync.Mutex
	own  *State
	size int
	// led is how many lists of administrators the states here were made with.
	led int
	// last is own, for the copies of the others.
	last atomic.Pointer[State]
}

// KeeperOptions are what a keeper is made of.
type KeeperOptions struct {
	Network *Network
	Log     *ledger.Log
	// Organization is whose ledger it is, and Seed that of the ledger's key,
	// which it reads the others with.
	Organization string
	Seed         []byte
	// Directory keeps the copies of the others.
	Directory string
	Client    *http.Client
	Now       func() time.Time
}

// neighbour is a copy of another organization's ledger.
type neighbour struct {
	name    string
	replica *ledger.Replica

	mu    sync.Mutex
	state *State
	size  int
	led   int
	tried time.Time
	err   error
	// last is the state, for who may not wait for another ledger.
	last atomic.Pointer[State]
}

// NewKeeper opens the copies. It reads them once somebody asks.
func NewKeeper(options KeeperOptions) (*Keeper, error) {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Client == nil {
		options.Client = &http.Client{Timeout: 10 * time.Second}
	}
	k := &Keeper{options: options, name: options.Organization, origin: ledger.Origin(options.Network.Environment(), options.Organization), others: map[string]*neighbour{}}
	for i := range options.Network.Organizations {
		o := &options.Network.Organizations[i]
		_, name, err := ledger.ParseOrigin(o.Ledger.Origin)
		if err != nil {
			return nil, err
		}
		if name == k.name {
			continue
		}
		replica, err := ledger.OpenReplica(o.Ledger, source(o, options.Client, k.introduce), k.name, options.Directory)
		if err != nil {
			return nil, err
		}
		k.others[name] = &neighbour{name: name, replica: replica}
	}
	return k, nil
}

func (k *Keeper) introduce(text func(at int64) []byte) (*reader, error) {
	who := &reader{By: k.origin, At: k.options.Now().Unix()}
	var err error
	who.Signature, err = ledger.SignAs(k.origin, k.options.Seed, text(who.At))
	return who, err
}

// Membership is who takes part by this keeper's own ledger.
func (k *Keeper) Membership() (*State, error) {
	entries, err := k.options.Log.All(k.name)
	if err != nil {
		return nil, err
	}
	return k.from(entries)
}

// Network is the one that it was made with.
func (k *Keeper) Network() *Network { return k.options.Network }

// heard are the last states of every ledger, and how many lists of administrators
// they have.
func (k *Keeper) heard() (states map[string]*State, led int) {
	states = map[string]*State{k.name: k.last.Load()}
	for name, other := range k.others {
		states[name] = other.last.Load()
	}
	for name, state := range states {
		if state != nil {
			led += len(state.boards[name])
		}
	}
	return states, led
}

func (k *Keeper) from(entries []ledger.Entry) (*State, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if others, led := k.heard(); k.own == nil || k.size != len(entries) || k.led != led {
		state, err := newMembership(k.options.Network, map[string]Books{k.name: {Entries: entries, Fresh: k.options.Now()}}, others)
		if err != nil {
			return nil, err
		}
		k.own, k.size, k.led = state, len(entries), led
		k.last.Store(state)
	}
	return k.own.at(k.name, k.options.Now()), nil
}

// Follow looks at every other ledger, whose policies can name witnesses for this
// one.
func (k *Keeper) Follow(ctx context.Context) error {
	var errs []error
	for organization := range k.others {
		_, err := k.of(ctx, organization, remembered)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// of is who takes part by an organization's ledger, by a copy that is no older than
// that.
func (k *Keeper) of(ctx context.Context, organization string, old time.Duration) (*State, error) {
	if organization == k.name {
		return k.Membership()
	}
	other := k.others[organization]
	if other == nil {
		return nil, fmt.Errorf("nobody knows organization %s", organization)
	}
	now := k.options.Now()
	other.mu.Lock()
	defer other.mu.Unlock()
	// Nobody waits for one that was away when this one looked for the first time.
	if other.state == nil || now.Sub(other.tried) >= old {
		other.err, other.tried = other.follow(ctx, k), now
	}
	if other.state == nil {
		return nil, fmt.Errorf("the ledger of %s cannot be read, so nobody knows who is suspended: %w", organization, other.err)
	}
	_, latest := other.replica.Entries()
	state := other.state.at(organization, latest.At)
	if err := state.Current(organization, now); err != nil {
		return nil, errors.Join(fmt.Errorf("nobody knows who is suspended: %w", err), other.err)
	}
	return state, nil
}

func (o *neighbour) follow(ctx context.Context, k *Keeper) error {
	if err := o.replica.Sync(ctx); err != nil {
		return err
	}
	entries, latest := o.replica.Entries()
	if others, led := k.heard(); o.state == nil || o.size != len(entries) || o.led != led {
		state, err := newMembership(k.options.Network, map[string]Books{o.name: {Entries: entries, Fresh: latest.At}}, others)
		if err != nil {
			return err
		}
		o.state, o.size, o.led = state, len(entries), led
		o.last.Store(state)
	}
	return nil
}

// at is the same state as of another time. Requests share the rest of it.
func (s *State) at(organization string, fresh time.Time) *State {
	same := *s
	same.Fresh = map[string]time.Time{organization: fresh}
	return &same
}

// Reader finds which organization a request to read is from. Somebody who is
// suspended, or whose key was replaced, is of none.
func (k *Keeper) Reader(r *http.Request) (string, error) {
	text, err := base64.StdEncoding.DecodeString(r.Header.Get(readerHeader))
	if err != nil || len(text) == 0 {
		return "", errors.New("say who reads the ledger")
	}
	var who reader
	if err := decode(text, &who); err != nil {
		return "", err
	}
	if age := k.options.Now().Sub(time.Unix(who.At, 0)); age > Clocks || age < -Clocks {
		return "", errors.New("the request is not of now")
	}
	said := readText(k.origin, r, who.At)
	if o := k.options.Network.ledger(who.By); o != nil {
		// Another ledger looks who is suspended here.
		_, name, _ := ledger.ParseOrigin(who.By)
		if who.Reading != nil {
			return "", errors.New("a ledger reads with its own key")
		}
		return name, ledger.VerifyAs(o.Ledger.Key, said, who.Signature)
	}
	organization := Signer{Name: who.By}.Organization()
	key, err := k.key(r.Context(), organization, &who)
	if err != nil {
		return "", err
	}
	if who.Reading != nil {
		if err := who.Reading.check(who.By, ledger.Origin(k.options.Network.Environment(), organization), key, k.options.Now()); err != nil {
			return "", err
		}
		key = who.Reading.Key
	}
	if !verifyPoint(key, "reader", said, who.Signature) {
		return "", fmt.Errorf("nothing shows that this is %s", who.By)
	}
	return organization, nil
}

// key is what somebody signs with now.
func (k *Keeper) key(ctx context.Context, organization string, who *reader) ([]byte, error) {
	state, err := k.of(ctx, organization, remembered)
	if err != nil {
		return nil, err
	}
	if key, _ := state.key(who.By, moment{}); key == nil {
		if state, err = k.of(ctx, organization, unknown); err != nil {
			return nil, err
		}
	}
	// Only who has a genuine enrolment is worth another look.
	if who.Member != nil && !state.knows(who.Member) && state.genuine(organization, who.Member) {
		if state, err = k.of(ctx, organization, 0); err != nil {
			return nil, err
		}
	}
	if key, admin := state.key(who.By, moment{}); admin {
		return key, nil
	}
	member := state.Members[who.By]
	switch {
	case member == nil:
		return nil, fmt.Errorf("nobody knows %s", who.By)
	case member.Suspended != "":
		return nil, fmt.Errorf("%s is suspended: %s", who.By, member.Suspended)
	}
	return member.SignKey, nil
}

func (s *State) knows(member *Signed) bool { return s.seen[member.ID()] }

func (s *State) genuine(organization string, member *Signed) bool {
	statement, _, err := s.Authenticate(organization, member)
	return err == nil && statement.Kind == KindMember && s.agreed(member, []string{organization}, moment{}) == nil
}

// Admit is what a ledger checks before it adds an entry: that somebody of its
// organization who may say this has signed it.
func (k *Keeper) Admit(ctx context.Context, e ledger.Entry) error {
	if e.Check() != nil || e.Hidden() {
		return errors.New("that is not an entry with its content")
	}
	var signed Signed
	if err := decode(e.Content, &signed); err != nil {
		return err
	}
	state, err := k.signers(ctx, &signed)
	if err != nil {
		return err
	}
	statement, by, err := state.Authenticate(k.name, &signed)
	if err != nil {
		return err
	}
	if slices.Contains(Unrecorded, statement.Kind) {
		return fmt.Errorf("a %s is not for a ledger that has begun", statement.Kind)
	}
	if err := statement.recordedIn(e); err != nil {
		return err
	}
	// Whoever is left out would not know that they miss something.
	if slices.Contains([]Kind{KindAdministrators, KindMember, KindSuspend}, statement.Kind) {
		for _, organization := range k.options.Network.Everybody() {
			if !slices.Contains(statement.Audience, organization) {
				return fmt.Errorf("a %s is for every organization to read, and this is not for %s", statement.Kind, organization)
			}
		}
	}
	if state.knows(&signed) {
		return nil
	}
	return state.would(pending{signed: &signed, statement: statement, where: Where{Organization: k.name}, by: by})
}

// signers is who takes part, after another look at the ledger of a partner whose
// administrator signed something and is not known.
func (k *Keeper) signers(ctx context.Context, signed *Signed) (*State, error) {
	state, err := k.Membership()
	if err != nil {
		return nil, err
	}
	for _, signature := range signed.Signatures {
		organization := Signer{Name: signature.By}.Organization()
		if k.others[organization] == nil || state.Admin(signature.By) {
			continue
		}
		if _, err := k.of(ctx, organization, unknown); err != nil {
			return nil, err
		}
	}
	return k.Membership()
}

// would checks a statement about members as if it were recorded, and changes
// nothing.
func (s *State) would(p pending) error {
	trial := *s
	trial.Members, trial.enrolled, trial.seen, trial.Refused, trial.pending = maps.Clone(s.Members), maps.Clone(s.enrolled), maps.Clone(s.seen), maps.Clone(s.Refused), nil
	return trial.take(p)
}

// source is a ledger as somebody reads it. Introduce signs what they say of
// themselves.
func source(o *Organization, client *http.Client, introduce func(text func(at int64) []byte) (*reader, error)) *ledger.Client {
	return &ledger.Client{URL: o.URL, HTTP: client, Sign: func(r *http.Request) error {
		who, err := introduce(func(at int64) []byte { return readText(o.Ledger.Origin, r, at) })
		if err != nil {
			return err
		}
		text, err := json.Marshal(who)
		if err != nil {
			return err
		}
		r.Header.Set(readerHeader, base64.StdEncoding.EncodeToString(text))
		return nil
	}}
}
