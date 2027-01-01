package vault

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Record is a statement of some kind that counts, and where it is.
type Record[T any] struct {
	ID    string
	By    string
	At    time.Time
	Where Where
	Body  T
	// recorded is when its ledger added it, which orders what is in different ones.
	recorded time.Time
}

// Where is a place in an organization's ledger.
type Where struct {
	Organization string
	Index        int64
}

// Enrolled is a member as it is now.
type Enrolled struct {
	Member
	Digest string
	// Since is when it was enrolled as it is, and First when it first was.
	Since     time.Time
	First     time.Time
	Suspended string
	signed    *Signed
}

// Books are a copy of one organization's ledger.
type Books struct {
	Entries []ledger.Entry
	// Fresh is when the ledger says that there was nothing more.
	Fresh time.Time
	// Signed is the checkpoint that they are of, with what witnesses added.
	Signed []byte
	// Witnessed is a time by which enough witnesses had seen it.
	Witnessed func(index int64, quorum ledger.Quorum) (time.Time, error)
}

// Clocks is how far those of members and witnesses may be apart.
const Clocks = 5 * time.Minute

// State is what follows from every ledger. It is made again from the start each
// time, so nothing but the ledgers can change it.
type State struct {
	Environment ledger.Environment
	Fresh       map[string]time.Time
	Members     map[string]*Enrolled
	// Policies are by digest, and InForce by secret.
	Policies map[string]*Record[Policy]
	InForce  map[string]*Record[Policy]
	// Waiting are policies and envelopes that everybody signed and that would be in
	// force, by secret, had their witnesses seen them in time.
	Waiting map[string]*Waiting
	// Envelopes are the latest of each secret.
	Envelopes    map[string]*Record[envelope.Envelope]
	Requests     map[string]*Record[Request]
	Offers       map[string]*Record[Offer]
	Releases     []*Record[Release]
	Refusals     []*Record[Refusal]
	Uses         map[string]*Record[Use]
	Results      map[string]*Record[Result]
	Observations []*Record[Observation]
	// Trips are those that are not cleared.
	Trips map[string]*Record[Trip]
	// Tripped has every event that was ever a trip, cleared or not, so that none
	// is stated again.
	Tripped map[string]bool
	// Ignored are statements that do not count, and why.
	Ignored []string
	// Refused is why a statement does not count, by its ID. Unseen are those that
	// lack only their witnesses, which can still come.
	Refused map[string]string
	Unseen  map[string]bool

	network *Network
	// boards are who administered each organization, in order.
	boards map[string][]board
	// unruly is why a change of administrators does not count.
	unruly  map[string]error
	roots   attest.Roots
	pending []pending
	// enrolled is every member as it ever was, by digest.
	enrolled map[string]*Enrolled
	// reigns are the policies that were in force for each secret, in order.
	reigns map[string][]*Record[Policy]
	seen   map[string]bool
	books  map[string]Books
}

// Waiting is a revision of a policy that its witnesses have not seen, or a version
// of an envelope.
type Waiting struct {
	Revision int
	Version  int
	Reason   error
}

func (w Waiting) String() string {
	if w.Version > 0 {
		return fmt.Sprintf("version %d of its envelope", w.Version)
	}
	return fmt.Sprintf("revision %d of its policy", w.Revision)
}

type pending struct {
	signed    *Signed
	statement *Statement
	where     Where
	by        string
	role      Role
	recorded  time.Time
	// unwitnessed is why the witnesses of its policy do not vouch for it.
	unwitnessed error
}

// NewState reads the copies of every ledger of a network.
func NewState(network *Network, books map[string]Books) (*State, error) {
	s, err := newMembership(network, books, nil)
	if err != nil {
		return nil, err
	}
	s.replay()
	return s, nil
}

// newMembership reads only who takes part, which each ledger says of its own
// organization. Others are states that know the administrators of organizations whose
// ledgers are not in the books.
func newMembership(network *Network, books map[string]Books, others map[string]*State) (*State, error) {
	roots, err := network.Roots()
	if err != nil {
		return nil, err
	}
	s := &State{
		Environment: network.Environment(), Fresh: map[string]time.Time{}, Members: map[string]*Enrolled{}, Policies: map[string]*Record[Policy]{}, InForce: map[string]*Record[Policy]{}, Waiting: map[string]*Waiting{}, books: books,
		Envelopes: map[string]*Record[envelope.Envelope]{}, Requests: map[string]*Record[Request]{}, Offers: map[string]*Record[Offer]{}, Uses: map[string]*Record[Use]{},
		Results: map[string]*Record[Result]{}, Trips: map[string]*Record[Trip]{}, Tripped: map[string]bool{}, Refused: map[string]string{}, Unseen: map[string]bool{}, network: network, boards: map[string][]board{}, unruly: map[string]error{}, roots: roots,
		enrolled: map[string]*Enrolled{}, reigns: map[string][]*Record[Policy]{}, seen: map[string]bool{},
	}
	// Everybody's administrators come first: they sign for each other.
	for i := range network.Organizations {
		o := &network.Organizations[i]
		_, name, err := ledger.ParseOrigin(o.Ledger.Origin)
		if err != nil {
			return nil, err
		}
		copied, has := books[name]
		if err := s.lead(o, copied.Entries, has); err != nil {
			return nil, err
		}
		if other := others[name]; !has && other != nil {
			s.boards[name] = other.boards[name]
		}
	}
	for _, organization := range slices.Sorted(maps.Keys(books)) {
		s.Fresh[organization] = books[organization].Fresh
		s.read(organization, books[organization].Entries)
	}
	return s, nil
}

func (s *State) ignore(where Where, id string, err error) {
	s.Ignored = append(s.Ignored, fmt.Sprintf("%s entry %d: %v", where.Organization, where.Index, err))
	if id != "" {
		s.Refused[id] = err.Error()
	}
}

// read goes through one ledger in order. A member's statements count only from
// when it is enrolled until it is suspended, with the key that it had then, and
// each only the first time: whoever has one could record it again.
func (s *State) read(organization string, entries []ledger.Entry) {
	for i, entry := range entries {
		where := Where{Organization: organization, Index: int64(i)}
		if i == 0 || entry.Hidden() {
			continue
		}
		var signed Signed
		if err := decode(entry.Content, &signed); err != nil {
			s.ignore(where, "", err)
			continue
		}
		if s.seen[signed.ID()] {
			continue
		}
		statement, by, err := s.authenticate(organization, &signed, moment{organization, where.Index, entry.Time()})
		if err != nil {
			// Not seen: the same statement may be there again with enough signatures.
			s.ignore(where, "", err)
			continue
		}
		if err := statement.recordedIn(entry); err != nil {
			s.ignore(where, signed.ID(), err)
			continue
		}
		if err := s.take(pending{signed: &signed, statement: statement, where: where, by: by, recorded: entry.Time()}); err != nil {
			s.ignore(where, signed.ID(), err)
		}
	}
}

func (s *State) take(p pending) error {
	if member := s.Members[p.by]; member != nil {
		if member.Suspended != "" {
			return fmt.Errorf("%s is suspended: %s", p.by, member.Suspended)
		}
		if member.Role == RoleHub {
			return fmt.Errorf("%s is a hub, which only reads", p.by)
		}
		p.role = member.Role
	}
	switch p.statement.Kind {
	case KindMember:
		if err := s.enrol(p); err != nil {
			return err
		}
	case KindSuspend:
		if err := s.suspend(p); err != nil {
			return err
		}
	case KindAdministrators:
		if err := s.administer(p); err != nil {
			return err
		}
	default:
		s.pending = append(s.pending, p)
		if slices.Contains(sequenced, p.statement.Kind) {
			// Whether it has enough signatures shows later. Until then, the same may
			// be there again with more of them.
			return nil
		}
	}
	s.counts(p)
	return nil
}

// sequenced is what has to be in order between ledgers.
var sequenced = []Kind{KindPolicy, KindEnvelope, KindClear}

func (s *State) counts(p pending) {
	s.seen[p.signed.ID()] = true
	delete(s.Refused, p.signed.ID())
}

// suspend takes a member of the same organization out, until it is enrolled
// again.
func (s *State) suspend(p pending) error {
	var body Suspend
	if err := p.statement.Read(KindSuspend, &body); err != nil {
		return err
	}
	if organization, _, _ := strings.Cut(body.Member, "/"); organization != p.where.Organization {
		return fmt.Errorf("%s cannot suspend %s", p.where.Organization, body.Member)
	}
	member := s.Members[body.Member]
	if member == nil {
		return fmt.Errorf("%s is not enrolled", body.Member)
	}
	suspended := *member
	suspended.Suspended = body.Reason + " (" + p.by + ")"
	// A date ahead of its record would keep the member from coming back.
	if suspended.Since = p.statement.At; suspended.Since.After(s.Fresh[p.where.Organization]) {
		suspended.Since = s.Fresh[p.where.Organization]
	}
	if suspended.Since.Before(member.Since) {
		suspended.Since = member.Since
	}
	s.Members[body.Member] = &suspended
	return nil
}

// adminKinds are what only administrators state.
var adminKinds = []Kind{KindAdministrators, KindMember, KindSuspend, KindPolicy, KindClear, KindConnect, KindInvite, KindWebhook, KindWatch, KindNetwork}

// Authenticate checks who made a statement for an organization's ledger. The
// first to sign it has to be of that organization, and every signature right.
func (s *State) Authenticate(organization string, signed *Signed) (statement *Statement, by string, err error) {
	return s.authenticate(organization, signed, now)
}

func (s *State) authenticate(organization string, signed *Signed, m moment) (statement *Statement, by string, err error) {
	if statement, err = signed.Statement(); err != nil {
		return nil, "", err
	}
	if origin := ledger.Origin(s.Environment, organization); statement.Ledger != origin {
		return nil, "", fmt.Errorf("the statement is for ledger %s, not %s", statement.Ledger, origin)
	}
	if len(signed.Signatures) == 0 {
		return nil, "", errors.New("nobody signed the statement")
	}
	for i, signature := range signed.Signatures {
		if slices.ContainsFunc(signed.Signatures[:i], func(other Signature) bool { return other.By == signature.By }) {
			return nil, "", fmt.Errorf("%s signed twice", signature.By)
		}
		key, admin := s.key(signature.By, m)
		if key == nil {
			return nil, "", fmt.Errorf("nobody knows %s", signature.By)
		}
		if !admin && slices.Contains(adminKinds, statement.Kind) {
			return nil, "", fmt.Errorf("a %s is for administrators, and %s is none", statement.Kind, signature.By)
		}
		if !verifyPoint(key, "statement", signed.Payload, signature.Value) {
			return nil, "", fmt.Errorf("the signature of %s is wrong", signature.By)
		}
	}
	by = signed.Signatures[0].By
	if !strings.HasPrefix(by, organization+"/") {
		return nil, "", fmt.Errorf("%s has a ledger of its own", by)
	}
	return statement, by, nil
}

func (s *State) key(name string, m moment) (key []byte, admin bool) {
	organization, short, _ := strings.Cut(name, "/")
	if b := s.board(organization, m); b != nil {
		if admin := b.find(short); admin != nil {
			return admin.Key, true
		}
	}
	if member := s.Members[name]; member != nil {
		return member.SignKey, false
	}
	return nil, false
}

// Admin reports whether somebody administers their organization.
func (s *State) Admin(name string) bool { return s.admin(name, now) }

func (s *State) admin(name string, m moment) bool {
	_, admin := s.key(name, m)
	return admin
}

// agreed checks that enough of the administrators of a moment signed, for each
// organization.
func (s *State) agreed(signed *Signed, organizations []string, m moment) error {
	for _, organization := range organizations {
		has, need := s.signed(organization, signed, m)
		if need == 0 {
			return fmt.Errorf("nobody knows organization %s", organization)
		}
		if has < need {
			return fmt.Errorf("%d of the %d administrators that %s needs signed it", has, need, organization)
		}
	}
	return nil
}

func record[T any](p pending, body T) *Record[T] {
	return &Record[T]{ID: p.signed.ID(), By: p.by, At: p.statement.At, Where: p.where, Body: body, recorded: p.recorded}
}

func (s *State) enrol(p pending) error {
	var member Member
	if err := p.statement.Read(KindMember, &member); err != nil {
		return err
	}
	if member.Organization != p.where.Organization {
		return fmt.Errorf("%s cannot enrol a member of %s", p.where.Organization, member.Organization)
	}
	if err := s.agreed(p.signed, []string{member.Organization}, p.moment()); err != nil {
		return err
	}
	if s.administered(member.ID(), p.moment()) {
		return fmt.Errorf("%s is an administrator's name", member.ID())
	}
	// Observers look at what happened since, so nobody may date it ahead.
	if at := p.statement.At; at.After(s.Fresh[member.Organization].Add(Clocks)) {
		return fmt.Errorf("member %s is enrolled as of %s, which is still to come", member.ID(), at.Format(time.RFC3339))
	}
	first := p.statement.At
	if before := s.Members[member.ID()]; before != nil {
		if !p.statement.At.After(before.Since) {
			return fmt.Errorf("member %s was enrolled or suspended after this was signed", member.ID())
		}
		first = before.First
	}
	if err := member.validate(s.network, p.statement.At, s.roots.Apple); err != nil {
		return fmt.Errorf("member %s: %w", member.ID(), err)
	}
	digest, err := member.Digest()
	if err != nil {
		return err
	}
	enrolled := &Enrolled{Member: member, Digest: digest, Since: p.statement.At, First: first, signed: p.signed}
	s.Members[member.ID()], s.enrolled[digest] = enrolled, enrolled
	return nil
}

// replay takes the statements by kind, since each depends on those before it,
// which can be in another ledger.
func (s *State) replay() {
	order := []struct {
		kind  Kind
		apply func(pending) error
	}{
		{KindPolicy, s.addPolicy}, {KindRequest, s.addRequest}, {KindOffer, s.addOffer}, {KindUse, s.addUse}, {KindEnvelope, s.addEnvelope},
		{KindRelease, s.addRelease}, {KindRefusal, s.addRefusal}, {KindResult, s.addResult}, {KindObservation, s.addObservation}, {KindTrip, s.addTrip}, {KindClear, s.addClear},
	}
	for _, step := range order {
		var those []pending
		for _, p := range s.pending {
			if p.statement.Kind == step.kind {
				those = append(those, p)
			}
		}
		s.witness(those)
		slices.SortStableFunc(those, func(a, b pending) int { return a.recorded.Compare(b.recorded) })
		if step.kind == KindEnvelope {
			// A later version may come from a use of the one before.
			slices.SortStableFunc(those, func(a, b pending) int { return version(a) - version(b) })
		}
		for _, p := range those {
			if slices.Contains(sequenced, step.kind) && s.seen[p.signed.ID()] {
				continue
			}
			if err := step.apply(p); err != nil {
				s.ignore(p.where, p.signed.ID(), err)
				s.Unseen[p.signed.ID()] = errors.Is(err, errUnseen)
				continue
			}
			s.counts(p)
		}
	}
	s.pending = nil
}

func version(p pending) int {
	var body envelope.Envelope
	// One that cannot be read is ignored later, with the reason.
	_ = json.Unmarshal(p.statement.Body, &body)
	return body.Version
}

func (s *State) addPolicy(p pending) error {
	var body Policy
	if err := p.statement.Read(KindPolicy, &body); err != nil {
		return err
	}
	if err := s.CheckPolicy(&body); err != nil {
		return err
	}
	if err := s.agreed(p.signed, s.Owners(&body.Policy), p.moment()); err != nil {
		return fmt.Errorf("policy %s: %w", body.Policy.Name, err)
	}
	digest, err := body.Policy.Digest()
	if err != nil {
		return err
	}
	if s.Policies[digest] != nil {
		return nil
	}
	// Either it is in force for all of its secrets, or for none.
	for _, secret := range body.Policy.Spec.Secrets {
		current := s.InForce[secret]
		switch {
		case current == nil:
		case current.Body.Policy.Name != body.Policy.Name:
			return fmt.Errorf("secret %s is of policy %s already", secret, current.Body.Policy.Name)
		case current.Body.Policy.Spec.Revision >= body.Policy.Spec.Revision:
			return fmt.Errorf("policy %s is at revision %d for secret %s, and revision %d does not come after it", body.Policy.Name, current.Body.Policy.Spec.Revision, secret, body.Policy.Spec.Revision)
		}
	}
	if p.unwitnessed != nil {
		// Whoever saw it may not go on by the one before.
		for _, secret := range body.Policy.Spec.Secrets {
			if waiting := s.Waiting[secret]; waiting == nil || waiting.Revision < body.Policy.Spec.Revision {
				s.Waiting[secret] = &Waiting{Revision: body.Policy.Spec.Revision, Reason: p.unwitnessed}
			}
		}
		return fmt.Errorf("policy %s: %w", body.Policy.Name, p.unwitnessed)
	}
	r := record(p, body)
	s.Policies[digest] = r
	for _, secret := range body.Policy.Spec.Secrets {
		if waiting := s.Waiting[secret]; waiting != nil && waiting.Revision <= body.Policy.Spec.Revision {
			delete(s.Waiting, secret)
		}
		s.InForce[secret] = r
		s.reigns[secret] = append(s.reigns[secret], r)
	}
	return nil
}

// Owners are who has to agree to a policy: the organizations that it is for, and
// those that share its secrets until now.
func (s *State) Owners(p *policy.VaultPolicy) []string {
	owners := slices.Clone(p.Spec.Organizations)
	for _, secret := range p.Spec.Secrets {
		if current := s.InForce[secret]; current != nil {
			owners = append(owners, current.Body.Policy.Spec.Organizations...)
		}
	}
	slices.Sort(owners)
	return slices.Compact(owners)
}

// superseded reports whether another policy was in force for a secret by a time.
func (s *State) superseded(secret string, p *Record[Policy], by time.Time) bool {
	return slices.ContainsFunc(s.reigns[secret], func(other *Record[Policy]) bool {
		return other.Body.Policy.Spec.Revision > p.Body.Policy.Spec.Revision && other.recorded.Before(by)
	})
}

// CheckPolicy checks a policy with the members that it is for, as they were when
// it was signed.
func (s *State) CheckPolicy(body *Policy) error {
	if err := body.Policy.Validate(); err != nil {
		return err
	}
	return body.Policy.ValidateParties(func(name string) (policy.Party, bool) {
		member := s.pinned(body, name)
		if member == nil {
			return policy.Party{}, false
		}
		party := policy.Party{Organization: member.Organization, Person: member.Person, Unattested: member.Device != nil && !member.Device.Attested()}
		switch member.On() {
		case policy.AWSNitro:
			party.Provider = "aws"
		case policy.Kubernetes:
			party.Provider = string(policy.Kubernetes)
		}
		return party, true
	})
}

// pinned finds a member as a policy means it, though it may be another by now.
func (s *State) pinned(body *Policy, name string) *Enrolled {
	member := s.enrolled[body.Members[name]]
	if member == nil || member.Name != name || !slices.Contains(body.Policy.Spec.Organizations, member.Organization) || (member.Role != RoleDevice && member.Role != RoleVault) {
		return nil
	}
	return member
}

// Holder finds the member that a policy means by a name: the one that was there
// when it was signed. One enrolled again with other keys needs a new policy.
func (s *State) Holder(body *Policy, name string) *Enrolled {
	for _, organization := range body.Policy.Spec.Organizations {
		member := s.Members[organization+"/"+name]
		if member != nil && member.Digest == body.Members[name] && (member.Role == RoleDevice || member.Role == RoleVault) {
			return member
		}
	}
	return nil
}

// Pins are the digests that a policy needs of its members now.
func (s *State) Pins(p *policy.VaultPolicy) (map[string]string, error) {
	pins := map[string]string{}
	for _, name := range p.Members() {
		for _, organization := range p.Spec.Organizations {
			member := s.Members[organization+"/"+name]
			if member == nil {
				continue
			}
			if pins[name] != "" {
				return nil, fmt.Errorf("two organizations have a member %s", name)
			}
			pins[name] = member.Digest
		}
		if pins[name] == "" {
			return nil, fmt.Errorf("%s is not enrolled", name)
		}
	}
	return pins, nil
}

func (s *State) addEnvelope(p pending) error {
	var body envelope.Envelope
	if err := p.statement.Read(KindEnvelope, &body); err != nil {
		return err
	}
	pol := s.Policies[body.Policy]
	if pol == nil || !pol.Body.Policy.Has(body.Secret) {
		return fmt.Errorf("the envelope of %s is of an unknown policy", body.Secret)
	}
	if !slices.Contains(pol.Body.Policy.Spec.Organizations, p.where.Organization) || !s.admin(p.by, p.moment()) && !s.reshared(p.by, body) {
		return fmt.Errorf("%s cannot replace %s", p.by, body.Secret)
	}
	if s.admin(p.by, p.moment()) {
		if err := s.agreed(p.signed, []string{p.where.Organization}, p.moment()); err != nil {
			return fmt.Errorf("the envelope of %s: %w", body.Secret, err)
		}
	}
	if s.superseded(body.Secret, pol, p.recorded) {
		return fmt.Errorf("the envelope of %s is of a policy that was not in force any more", body.Secret)
	}
	if err := matchGroups(&body, &pol.Body.Policy); err != nil {
		return err
	}
	current, want := s.Envelopes[body.Secret], 1
	if current != nil {
		want = current.Body.Version + 1
	}
	if body.Version != want {
		return fmt.Errorf("the envelope of %s is version %d, and the next is %d", body.Secret, body.Version, want)
	}
	waiting := s.Waiting[body.Secret]
	if p.unwitnessed != nil {
		// Others may see it with its witnesses, so nobody goes on with the one before.
		if waiting == nil {
			s.Waiting[body.Secret] = &Waiting{Version: body.Version, Reason: p.unwitnessed}
		}
		return fmt.Errorf("the envelope of %s: %w", body.Secret, p.unwitnessed)
	}
	if waiting != nil && waiting.Version == body.Version {
		delete(s.Waiting, body.Secret)
	}
	s.Envelopes[body.Secret] = record(p, body)
	return nil
}

// reshared reports whether a vault was asked to make this envelope.
func (s *State) reshared(vault string, body envelope.Envelope) bool {
	for id, use := range s.Uses {
		request := s.Requests[id]
		current := s.Envelopes[body.Secret]
		if use.By != vault || request == nil || request.Body.Secret != body.Secret || current == nil || request.Body.Envelope != current.ID || request.Body.Policy != body.Policy {
			continue
		}
		if operation := s.Policies[body.Policy].Body.Policy.FindOperation(request.Body.Operation); operation != nil && operation.Kind == policy.Reshare {
			return true
		}
	}
	return false
}

func matchGroups(e *envelope.Envelope, p *policy.VaultPolicy) error {
	if e.Signs() != p.Spec.Threshold {
		return errors.New("only a policy with threshold has shares that sign, and it has no others")
	}
	if e.Signs() {
		if _, err := e.Public(); err != nil {
			return err
		}
	}
	if len(e.Groups) != len(p.Spec.Groups) {
		return errors.New("the envelope has other groups than its policy")
	}
	for i, g := range p.Spec.Groups {
		var holders []string
		for j, share := range e.Groups[i].Shares {
			if share.Index != uint64(j+1) {
				return fmt.Errorf("the share of %s has index %d, not %d", share.Holder, share.Index, j+1)
			}
			holders = append(holders, share.Holder)
		}
		if e.Groups[i].Name != g.Name || e.Groups[i].Need != g.Need || !slices.Equal(holders, g.Members) {
			return fmt.Errorf("group %s of the envelope is not that of its policy", g.Name)
		}
	}
	return nil
}

func (s *State) addRequest(p pending) error {
	var body Request
	if err := p.statement.Read(KindRequest, &body); err != nil {
		return err
	}
	if s.Policies[body.Policy] == nil {
		return fmt.Errorf("the request for %s is of an unknown policy", body.Secret)
	}
	s.Requests[p.signed.ID()] = record(p, body)
	return nil
}

func (s *State) addOffer(p pending) error {
	var body Offer
	if err := p.statement.Read(KindOffer, &body); err != nil {
		return err
	}
	if request := s.Requests[body.Request]; request == nil || request.Body.Executor != p.by {
		return fmt.Errorf("%s was not asked for its offer", p.by)
	}
	s.Offers[p.signed.ID()] = record(p, body)
	return nil
}

func (s *State) addUse(p pending) error {
	var body Use
	if err := p.statement.Read(KindUse, &body); err != nil {
		return err
	}
	offer := s.Offers[body.Offer]
	if offer == nil || offer.Body.Request != body.Request || offer.By != p.by {
		return fmt.Errorf("%s made no such offer", p.by)
	}
	if s.Uses[body.Request] != nil {
		return errors.New("the request was used already")
	}
	s.Uses[body.Request] = record(p, body)
	return nil
}

func (s *State) addRelease(p pending) error {
	var body Release
	if err := p.statement.Read(KindRelease, &body); err != nil {
		return err
	}
	if offer := s.Offers[body.Offer]; offer == nil || offer.Body.Request != body.Request {
		return errors.New("the release is for no offer")
	}
	s.Releases = append(s.Releases, record(p, body))
	return nil
}

func (s *State) addRefusal(p pending) error {
	var body Refusal
	if err := p.statement.Read(KindRefusal, &body); err != nil {
		return err
	}
	s.Refusals = append(s.Refusals, record(p, body))
	return nil
}

func (s *State) addResult(p pending) error {
	var body Result
	if err := p.statement.Read(KindResult, &body); err != nil {
		return err
	}
	if use := s.Uses[body.Request]; use == nil || use.By != p.by || s.Results[body.Request] != nil {
		return fmt.Errorf("%s has no result to give", p.by)
	}
	s.Results[body.Request] = record(p, body)
	return nil
}

// observer reports whether somebody is there to check vaults.
func (s *State) observer(name string) error {
	if member := s.Members[name]; member == nil || member.Role != RoleObserver || member.Suspended != "" {
		return fmt.Errorf("%s is not an observer", name)
	}
	return nil
}

func (s *State) addObservation(p pending) error {
	var body Observation
	if err := p.statement.Read(KindObservation, &body); err != nil {
		return err
	}
	if err := s.observer(p.by); err != nil {
		return err
	}
	s.Observations = append(s.Observations, record(p, body))
	return nil
}

func (s *State) addTrip(p pending) error {
	var body Trip
	if err := p.statement.Read(KindTrip, &body); err != nil {
		return err
	}
	// It stays when its observer leaves later.
	organization := p.where.Organization
	if p.role != RoleObserver || !slices.Contains(s.Affected(body.Vault), organization) {
		return fmt.Errorf("%s does not observe %s", p.by, body.Vault)
	}
	s.Trips[p.signed.ID()] = record(p, body)
	s.Tripped[body.Vault+" "+body.Event] = true
	return nil
}

func (s *State) addClear(p pending) error {
	var body Clear
	if err := p.statement.Read(KindClear, &body); err != nil {
		return err
	}
	trip := s.Trips[body.Trip]
	if trip == nil {
		return errors.New("there is no such trip")
	}
	// A ledger could date it before a policy whose organizations have to sign too, so
	// their witnesses have to have seen it then.
	for _, pol := range s.Policies {
		if member := s.pinned(&pol.Body, name(trip.Body.Vault)); member == nil || member.ID() != trip.Body.Vault {
			continue
		}
		if err := s.witnessed(p.where, &pol.Body); err != nil {
			return err
		}
	}
	if err := s.agreed(p.signed, s.affected(trip.Body.Vault, func(pol *Record[Policy]) bool { return !pol.recorded.After(p.recorded) }), p.moment()); err != nil {
		return err
	}
	delete(s.Trips, body.Trip)
	return nil
}

// Challenge reads what an observer asks of a vault.
func (s *State) Challenge(signed *Signed, now time.Time) (*Challenge, string, error) {
	if len(signed.Signatures) != 1 {
		return nil, "", errors.New("one observer signs a challenge")
	}
	statement, by, err := s.Authenticate(Signer{Name: signed.Signatures[0].By}.Organization(), signed)
	if err != nil {
		return nil, "", err
	}
	if err := s.observer(by); err != nil {
		return nil, "", err
	}
	if age := now.Sub(statement.At); age > 5*time.Minute || age < -5*time.Minute {
		return nil, "", errors.New("the challenge is not of now")
	}
	var body Challenge
	return &body, by, statement.Read(KindChallenge, &body)
}

// Affected are the organizations that rely on a vault, or did.
func (s *State) Affected(vault string) []string {
	return s.affected(vault, func(*Record[Policy]) bool { return true })
}

func (s *State) affected(vault string, counts func(*Record[Policy]) bool) []string {
	organization, name, _ := strings.Cut(vault, "/")
	affected := []string{organization}
	for _, p := range s.Policies {
		if member := s.pinned(&p.Body, name); member != nil && member.ID() == vault && counts(p) {
			affected = append(affected, p.Body.Policy.Spec.Organizations...)
		}
	}
	slices.Sort(affected)
	return slices.Compact(affected)
}

// Current checks that a copy of an organization's ledger is of now, so that a
// suspension in it could not be missing.
func (s *State) Current(organization string, now time.Time) error {
	if age := now.Sub(s.Fresh[organization]); age > Clocks || age < -Clocks {
		return fmt.Errorf("the ledger of %s is of %s", organization, s.Fresh[organization].UTC().Format(time.RFC3339))
	}
	return nil
}
