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
}

// Where is a place in an organization's ledger.
type Where struct {
	Organization string
	Index        int64
}

// Enrolled is a member as it is now.
type Enrolled struct {
	Member
	Digest    string
	Since     time.Time
	Suspended string
}

// Books are a copy of one organization's ledger.
type Books struct {
	Entries []ledger.Entry
	// Fresh is when witnesses last vouched that there was nothing more.
	Fresh time.Time
}

// State is what follows from every ledger. It is made again from the start each
// time, so nothing but the ledgers can change it.
type State struct {
	Environment ledger.Environment
	Fresh       map[string]time.Time
	Members     map[string]*Enrolled
	// Policies are by digest, and InForce by secret.
	Policies map[string]*Record[Policy]
	InForce  map[string]*Record[Policy]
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

	network  *Network
	genesis  map[string]Genesis
	roots    attest.Roots
	pending  []pending
	suspends []Record[Suspend]
}

type pending struct {
	signed    *Signed
	statement *Statement
	where     Where
	by        string
}

// NewState reads the copies of every ledger of a network.
func NewState(network *Network, books map[string]Books) (*State, error) {
	roots, err := network.Roots()
	if err != nil {
		return nil, err
	}
	s := &State{
		Environment: network.Environment(), Fresh: map[string]time.Time{}, Members: map[string]*Enrolled{}, Policies: map[string]*Record[Policy]{}, InForce: map[string]*Record[Policy]{},
		Envelopes: map[string]*Record[envelope.Envelope]{}, Requests: map[string]*Record[Request]{}, Offers: map[string]*Record[Offer]{}, Uses: map[string]*Record[Use]{},
		Results: map[string]*Record[Result]{}, Trips: map[string]*Record[Trip]{}, Tripped: map[string]bool{}, network: network, genesis: map[string]Genesis{}, roots: roots,
	}
	// Everybody's first entry comes first: administrators sign for each other.
	for _, o := range network.Organizations {
		genesis, err := o.genesis()
		if err != nil {
			return nil, err
		}
		s.genesis[genesis.Organization] = *genesis
	}
	for _, organization := range slices.Sorted(maps.Keys(books)) {
		s.Fresh[organization] = books[organization].Fresh
		s.read(organization, books[organization].Entries)
	}
	for _, suspend := range s.suspends {
		if member := s.Members[suspend.Body.Member]; member != nil {
			member.Suspended = suspend.Body.Reason + " (" + suspend.By + ")"
		}
	}
	s.replay()
	return s, nil
}

func (s *State) ignore(where Where, err error) {
	s.Ignored = append(s.Ignored, fmt.Sprintf("%s entry %d: %v", where.Organization, where.Index, err))
}

// read goes through one ledger in order. A member's statements count only from
// when it is enrolled, and with the key that it had then.
func (s *State) read(organization string, entries []ledger.Entry) {
	for i, entry := range entries {
		where := Where{Organization: organization, Index: int64(i)}
		if i == 0 || entry.Hidden() {
			continue
		}
		var signed Signed
		if err := decode(entry.Content, &signed); err != nil {
			s.ignore(where, err)
			continue
		}
		statement, by, err := s.Authenticate(organization, &signed)
		if err != nil {
			s.ignore(where, err)
			continue
		}
		p := pending{signed: &signed, statement: statement, where: where, by: by}
		switch statement.Kind {
		case KindMember:
			err = s.enrol(p)
		case KindSuspend:
			var body Suspend
			if err = statement.Read(KindSuspend, &body); err == nil {
				s.suspends = append(s.suspends, *record(p, body))
			}
		default:
			s.pending = append(s.pending, p)
		}
		if err != nil {
			s.ignore(where, err)
		}
	}
}

// adminKinds are what only administrators state.
var adminKinds = []Kind{KindMember, KindSuspend, KindPolicy, KindClear}

// Authenticate checks who made a statement for an organization's ledger. The
// first to sign it has to be of that organization, and every signature right.
func (s *State) Authenticate(organization string, signed *Signed) (statement *Statement, by string, err error) {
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
		key, admin := s.key(signature.By)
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

func (s *State) key(name string) (key []byte, admin bool) {
	organization, short, _ := strings.Cut(name, "/")
	for _, admin := range s.genesis[organization].Admins {
		if admin.Name == short {
			return admin.Key, true
		}
	}
	if member := s.Members[name]; member != nil {
		return member.SignKey, false
	}
	return nil, false
}

// Admin reports whether somebody administers their organization.
func (s *State) Admin(name string) bool {
	_, admin := s.key(name)
	return admin
}

// agreed checks that enough administrators of each organization signed.
func (s *State) agreed(signed *Signed, organizations []string) error {
	for _, organization := range organizations {
		genesis, known := s.genesis[organization]
		if !known {
			return fmt.Errorf("nobody knows organization %s", organization)
		}
		count := 0
		for _, signature := range signed.Signatures {
			if strings.HasPrefix(signature.By, organization+"/") {
				count++
			}
		}
		if count < genesis.Need {
			return fmt.Errorf("%d of the %d administrators that %s needs signed it", count, genesis.Need, organization)
		}
	}
	return nil
}

func record[T any](p pending, body T) *Record[T] {
	return &Record[T]{ID: p.signed.ID(), By: p.by, At: p.statement.At, Where: p.where, Body: body}
}

func (s *State) enrol(p pending) error {
	var member Member
	if err := p.statement.Read(KindMember, &member); err != nil {
		return err
	}
	if member.Organization != p.where.Organization {
		return fmt.Errorf("%s cannot enrol a member of %s", p.where.Organization, member.Organization)
	}
	if err := s.agreed(p.signed, []string{member.Organization}); err != nil {
		return err
	}
	if s.Admin(member.ID()) {
		return fmt.Errorf("%s is an administrator's name", member.ID())
	}
	if err := member.validate(s.Environment, p.statement.At, s.roots.Apple); err != nil {
		return fmt.Errorf("member %s: %w", member.ID(), err)
	}
	digest, err := member.Digest()
	if err != nil {
		return err
	}
	s.Members[member.ID()] = &Enrolled{Member: member, Digest: digest, Since: p.statement.At}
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
		if step.kind == KindEnvelope {
			// A later version may come from a use of the one before.
			slices.SortStableFunc(those, func(a, b pending) int { return version(a) - version(b) })
		}
		for _, p := range those {
			if err := step.apply(p); err != nil {
				s.ignore(p.where, err)
			}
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
	if err := s.agreed(p.signed, body.Policy.Spec.Organizations); err != nil {
		return fmt.Errorf("policy %s: %w", body.Policy.Name, err)
	}
	digest, err := body.Policy.Digest()
	if err != nil {
		return err
	}
	if s.Policies[digest] != nil {
		return nil
	}
	r := record(p, body)
	s.Policies[digest] = r
	for _, secret := range body.Policy.Spec.Secrets {
		current := s.InForce[secret]
		switch {
		case current == nil:
		case current.Body.Policy.Name != body.Policy.Name:
			return fmt.Errorf("secret %s is of policy %s already", secret, current.Body.Policy.Name)
		case current.Body.Policy.Spec.Revision == body.Policy.Spec.Revision:
			return fmt.Errorf("policy %s has two versions of revision %d", body.Policy.Name, body.Policy.Spec.Revision)
		case current.Body.Policy.Spec.Revision > body.Policy.Spec.Revision:
			continue
		}
		s.InForce[secret] = r
	}
	return nil
}

// CheckPolicy checks a policy with the members that it is for.
func (s *State) CheckPolicy(body *Policy) error {
	if err := body.Policy.Validate(); err != nil {
		return err
	}
	return body.Policy.ValidateParties(func(name string) (policy.Party, bool) {
		member := s.Holder(body, name)
		if member == nil {
			return policy.Party{}, false
		}
		party := policy.Party{Organization: member.Organization, Person: member.Person}
		if member.AWS != nil {
			party.Provider = "aws"
		}
		return party, true
	})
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
	organization, _, _ := strings.Cut(p.by, "/")
	if !slices.Contains(pol.Body.Policy.Spec.Organizations, organization) || !s.Admin(p.by) && !s.reshared(p.by, body) {
		return fmt.Errorf("%s cannot replace %s", p.by, body.Secret)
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
	if len(e.Groups) != len(p.Spec.Groups) {
		return errors.New("the envelope has other groups than its policy")
	}
	for i, g := range p.Spec.Groups {
		var holders []string
		for _, share := range e.Groups[i].Shares {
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
	if err := s.observer(p.by); err != nil {
		return err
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
	if err := s.agreed(p.signed, s.Affected(trip.Body.Vault)); err != nil {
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

// Affected are the organizations that rely on a vault.
func (s *State) Affected(vault string) []string {
	organization, name, _ := strings.Cut(vault, "/")
	affected := []string{organization}
	for _, p := range s.Policies {
		if s.Holder(&p.Body, name) != nil {
			affected = append(affected, p.Body.Policy.Spec.Organizations...)
		}
	}
	slices.Sort(affected)
	return slices.Compact(affected)
}
