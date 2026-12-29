package vault

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Administrators are those of an organization from the place of this statement in
// its ledger on, in place of those before. Before the first, they are the genesis's.
type Administrators struct {
	// Revision is one more than that of the list before, so that of two changes that
	// were made at once only the first counts.
	Revision int             `json:"revision"`
	Admins   []Administrator `json:"admins"`
	Need     int             `json:"need"`
	Reason   string          `json:"reason,omitempty"`
}

// String has their names in one line.
func (a Administrators) String() string {
	var names []string
	for _, admin := range a.Admins {
		names = append(names, admin.Name)
	}
	return fmt.Sprintf("%s, and %d of them have to sign", strings.Join(names, ", "), a.Need)
}

// Cautions are for who is about to sign such a list, or has it.
func (a Administrators) Cautions() []string {
	if len(a.Admins) == 1 {
		return []string{"If " + a.Admins[0].Name + " loses their key, nobody can manage this vault again."}
	}
	people := map[string]bool{}
	for _, admin := range a.Admins {
		people[admin.Person] = true
	}
	if a.Need == len(people) && a.Need > 1 {
		return []string{"Everybody has to sign, so if one person loses their keys, nobody can manage this vault again."}
	}
	if a.Need == 1 {
		return []string{"Any administrator can remove the others, also from a stolen device."}
	}
	return nil
}

// Administrator is a key that signs for an organization. All keys of a person count
// as one.
type Administrator struct {
	Name   string `json:"name"`
	Person string `json:"person"`
	Key    []byte `json:"key"`
	// Accepts is the key's own signature that it is this administrator. Those of the
	// genesis have none.
	Accepts []byte `json:"accepts,omitempty"`
}

func (a *Administrator) text(origin string) ([]byte, error) {
	return json.Marshal([]any{origin, a.Name, a.Person, a.Key})
}

// Accept has the administrator agree, for one ledger.
func (a *Administrator) Accept(origin string, key crypto.Signer) error {
	text, err := a.text(origin)
	if err != nil {
		return err
	}
	a.Accepts, err = key.Sign(rand.Reader, signedHash("administrator", text), crypto.SHA256)
	return err
}

// plain is a name that cannot look like two, or like nothing.
func plain(name string) bool {
	return name != "" && len(name) <= 100 && !strings.ContainsFunc(name, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) && !strings.ContainsRune("._-+@", r)
	})
}

// Changes says in sentences what a list changes, for who is about to sign it. A key is
// what matters, so another one is never left out.
func (a Administrators) Changes(before Administrators) (all []string) {
	for _, admin := range a.Admins {
		known := before.find(admin.Name)
		if known == nil {
			all = append(all, fmt.Sprintf("Adds %s, who is %s.", admin.Name, admin.Person))
			continue
		}
		if !bytes.Equal(known.Key, admin.Key) {
			all = append(all, fmt.Sprintf("Replaces the key of %s. Ask them whether the new one is theirs.", admin.Name))
		}
		if known.Person != admin.Person {
			all = append(all, fmt.Sprintf("Says that %s is %s, and not %s.", admin.Name, admin.Person, known.Person))
		}
	}
	for _, admin := range before.Admins {
		if a.find(admin.Name) == nil {
			all = append(all, fmt.Sprintf("Removes %s, who is %s.", admin.Name, admin.Person))
		}
	}
	if a.Need != before.Need {
		all = append(all, fmt.Sprintf("Has %d people sign from then on, and not %d.", a.Need, before.Need))
	}
	return all
}

// Check finds what is wrong with an administrator who is new to a ledger.
func (a *Administrator) Check(origin string) error {
	if !plain(a.Name) || !plain(a.Person) || !onP256(a.Key) {
		return fmt.Errorf("administrator %q of %q needs a P-256 key, and a name and a person of letters, digits and any of . _ - + @", a.Name, a.Person)
	}
	text, err := a.text(origin)
	if err != nil {
		return err
	}
	if !verifyPoint(a.Key, "administrator", text, a.Accepts) {
		return fmt.Errorf("%s did not agree to be an administrator of %s", a.Name, origin)
	}
	return nil
}

// Digest names an administrator by all that they agreed to.
func (a *Administrator) Digest() (string, error) {
	text, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:]), nil
}

// Find is an administrator by their digest, or nil.
func (a *Administrators) Find(digest string) *Administrator {
	for i := range a.Admins {
		if own, err := a.Admins[i].Digest(); err == nil && own == digest {
			return &a.Admins[i]
		}
	}
	return nil
}

func (a *Administrators) find(name string) *Administrator {
	for i := range a.Admins {
		if a.Admins[i].Name == name {
			return &a.Admins[i]
		}
	}
	return nil
}

// follows checks a list by the one before it.
func (a *Administrators) follows(before *Administrators, origin string) error {
	if a.Revision > before.Revision+1 {
		return fmt.Errorf("the list of administrators is revision %d, and the next is %d: one before it cannot be read here, so get what telltale vault network show prints from one of them", a.Revision, before.Revision+1)
	}
	if a.Revision != before.Revision+1 {
		return fmt.Errorf("the list of administrators is revision %d, and the next is %d", a.Revision, before.Revision+1)
	}
	people := map[string]bool{}
	for i := range a.Admins {
		admin := &a.Admins[i]
		if slices.ContainsFunc(a.Admins[:i], func(other Administrator) bool {
			return other.Name == admin.Name || string(other.Key) == string(admin.Key)
		}) {
			return fmt.Errorf("administrator %s is there twice", admin.Name)
		}
		if known := before.find(admin.Name); known == nil || known.Person != admin.Person || string(known.Key) != string(admin.Key) {
			if err := admin.Check(origin); err != nil {
				return err
			}
		}
		people[admin.Person] = true
	}
	if a.Need < 1 || a.Need > len(people) {
		return fmt.Errorf("%s needs %d of its %d administrators, counting each person once", origin, a.Need, len(people))
	}
	return nil
}

// board is a list of administrators, and from where on it is in force.
type board struct {
	Administrators
	entry ledger.Entry
	id    string
	index int64
}

// moment is a place in a ledger. What is in others is ordered by its time.
type moment struct {
	organization string
	index        int64
	at           time.Time
}

// now is after everything that was recorded.
var now = moment{}

func (p *pending) moment() moment {
	if p.recorded.IsZero() {
		return now
	}
	return moment{p.where.Organization, p.where.Index, p.recorded}
}

// before reports whether a list was in force at a moment. Between ledgers only seconds
// are known. In the same one the change counts first, so that nobody who left does.
func (b *board) before(organization string, m moment) bool {
	if m == now {
		return true
	}
	if organization == m.organization {
		return b.index < m.index
	}
	return !b.entry.Time().After(m.at)
}

// board is who administers an organization at a moment, or nil if nobody knows it.
func (s *State) board(organization string, m moment) *board {
	boards := s.boards[organization]
	for i := len(boards) - 1; i > 0; i-- {
		if b := &boards[i]; b.before(organization, m) {
			return b
		}
	}
	if len(boards) == 0 {
		return nil
	}
	return &boards[0]
}

// lead finds every list of administrators of an organization. Only its ledger says
// where one counts from. Without a copy of that, they are those of the network.
func (s *State) lead(o *Organization, entries []ledger.Entry, copied bool) error {
	genesis, err := o.genesis()
	if err != nil {
		return err
	}
	name, first := genesis.Organization, board{Administrators: Administrators{Need: genesis.Need}, entry: o.First}
	for _, admin := range genesis.Admins {
		first.Admins = append(first.Admins, Administrator{Name: admin.Name, Person: admin.Name, Key: admin.Key})
	}
	s.boards[name] = []board{first}
	told := map[string]ledger.Entry{}
	for i, entry := range o.Administrators {
		if entry.Hidden() || entry.Check() != nil {
			return fmt.Errorf("the administrators of %s: entry %d is not whole", name, i+1)
		}
		told[entry.Digest] = entry
		if copied {
			continue
		}
		if err := s.change(name, entry, int64(i+1)); err != nil {
			return fmt.Errorf("the administrators of %s: %w", name, err)
		}
	}
	for i, entry := range entries {
		if entry.Hidden() {
			whole, is := told[entry.Digest]
			if !is {
				continue
			}
			whole.At, whole.Audience = entry.At, entry.Audience
			entry = whole
		}
		// Reading the ledger says why one does not count.
		_ = s.change(name, entry, int64(i))
	}
	return nil
}

// change takes a list of administrators from an entry. Any other entry changes
// nothing.
func (s *State) change(organization string, entry ledger.Entry, index int64) error {
	var signed Signed
	if err := decode(entry.Content, &signed); err != nil {
		return err
	}
	statement, err := signed.Statement()
	if err != nil || statement.Kind != KindAdministrators {
		return err
	}
	id := signed.ID()
	if s.leads(organization, id) {
		return nil
	}
	next, err := s.next(organization, &signed, moment{organization, index, entry.Time()})
	if err == nil {
		err = statement.recordedIn(entry)
	}
	if err != nil {
		s.unruly[id] = err
		return err
	}
	delete(s.unruly, id)
	s.boards[organization] = append(s.boards[organization], board{Administrators: *next, entry: entry, id: id, index: index})
	return nil
}

func (s *State) leads(organization, id string) bool {
	return slices.ContainsFunc(s.boards[organization], func(b board) bool { return b.id == id })
}

// next reads a list that enough of the administrators of a moment signed.
func (s *State) next(organization string, signed *Signed, m moment) (*Administrators, error) {
	for _, signature := range signed.Signatures {
		// Whether others administer theirs is not known yet, and could differ by reader.
		if !strings.HasPrefix(signature.By, organization+"/") {
			return nil, fmt.Errorf("%s has nothing to say about who administers %s", signature.By, organization)
		}
	}
	statement, _, err := s.authenticate(organization, signed, m)
	if err != nil {
		return nil, err
	}
	var body Administrators
	if err := statement.Read(KindAdministrators, &body); err != nil {
		return nil, err
	}
	if err := body.follows(&s.board(organization, m).Administrators, ledger.Origin(s.Environment, organization)); err != nil {
		return nil, err
	}
	return &body, s.agreed(signed, []string{organization}, m)
}

// administer checks a list that the ledger has, or one that it would get.
func (s *State) administer(p pending) error {
	if !p.recorded.IsZero() {
		return s.unruly[p.signed.ID()]
	}
	next, err := s.next(p.where.Organization, p.signed, now)
	if err != nil {
		return err
	}
	return s.clash(p.where.Organization, next)
}

func (s *State) clash(organization string, next *Administrators) error {
	for _, admin := range next.Admins {
		if id := organization + "/" + admin.Name; s.Members[id] != nil {
			return fmt.Errorf("%s is a member's name", id)
		}
	}
	return nil
}

// CheckAdministrators checks a list that nobody signed yet.
func (s *State) CheckAdministrators(organization string, next *Administrators) error {
	b := s.board(organization, now)
	if b == nil {
		return fmt.Errorf("nobody knows organization %s", organization)
	}
	return errors.Join(next.follows(&b.Administrators, ledger.Origin(s.Environment, organization)), s.clash(organization, next))
}

// CheckNewcomer finds why somebody could not become an administrator, before anybody
// invites them. Need is how many people would have to sign, or zero for as many as now.
func (s *State) CheckNewcomer(organization string, a Administrator, need int) error {
	next := s.Administration(organization)
	next.Admins = append(slices.DeleteFunc(next.Admins, func(known Administrator) bool { return known.Name == a.Name }), a)
	people := map[string]bool{}
	for _, admin := range next.Admins {
		people[admin.Person] = true
	}
	if need = max(need, next.Need); need > len(people) {
		return fmt.Errorf("%d people cannot have to sign where there are %d", need, len(people))
	}
	return s.clash(organization, &next)
}

// Administration is who administers an organization now.
func (s *State) Administration(organization string) Administrators {
	b := s.board(organization, now)
	if b == nil {
		return Administrators{}
	}
	is := b.Administrators
	is.Admins = slices.Clone(is.Admins)
	return is
}

// Appointed is the statement that made the administrators of an organization those of
// now.
func (s *State) Appointed(organization string) (*Signed, error) {
	b := s.board(organization, now)
	if b == nil {
		return nil, fmt.Errorf("nobody knows organization %s", organization)
	}
	var signed Signed
	return &signed, decode(b.entry.Content, &signed)
}

// Overtaken reports whether a list of administrators was made for others than those of
// now, so that it never counts any more.
func (s *State) Overtaken(signed *Signed) bool {
	statement, err := signed.Statement()
	if err != nil || statement.Kind != KindAdministrators {
		return false
	}
	_, organization, err := ledger.ParseOrigin(statement.Ledger)
	var next Administrators
	return err == nil && statement.Read(KindAdministrators, &next) == nil && next.Revision <= s.Administration(organization).Revision
}

// administered reports whether that was an administrator's name at a moment, or before.
func (s *State) administered(id string, m moment) bool {
	organization, short, _ := strings.Cut(id, "/")
	for i := range s.boards[organization] {
		if b := &s.boards[organization][i]; (i == 0 || b.before(organization, m)) && b.find(short) != nil {
			return true
		}
	}
	return false
}

// Signed is how many people of an organization signed something who administer it
// now, and how many have to.
func (s *State) Signed(organization string, signed *Signed) (has, need int) {
	return s.signed(organization, signed, now)
}

func (s *State) signed(organization string, signed *Signed, m moment) (has, need int) {
	b := s.board(organization, m)
	if b == nil {
		return 0, 0
	}
	people := map[string]bool{}
	for _, signature := range signed.Signatures {
		if of, short, _ := strings.Cut(signature.By, "/"); of == organization {
			if admin := b.find(short); admin != nil {
				people[admin.Person] = true
			}
		}
	}
	return len(people), b.Need
}

// Vouched checks that enough administrators signed something, by those of any time.
// It is for who has read no ledger, which alone says whether they still were.
func (s *State) Vouched(organization string, signed *Signed) (statement *Statement, err error) {
	boards := s.boards[organization]
	for i := len(boards); i > 0; i-- {
		then := *s
		then.boards = map[string][]board{organization: boards[:i]}
		if statement, _, err = then.Authenticate(organization, signed); err == nil {
			if err = then.agreed(signed, []string{organization}, now); err == nil {
				return statement, nil
			}
		}
	}
	if err == nil {
		err = fmt.Errorf("nobody knows organization %s", organization)
	}
	return nil, err
}

// Complete is a network with every change of administrators that is known here, for
// somebody who has read no ledger. What a ledger says is in place of what the network
// had.
func (s *State) Complete(n *Network) *Network {
	whole := *n
	whole.Organizations = slices.Clone(n.Organizations)
	for i := range whole.Organizations {
		o := &whole.Organizations[i]
		_, name, _ := ledger.ParseOrigin(o.Ledger.Origin)
		_, read := s.books[name]
		if boards := s.boards[name]; len(boards) > 0 && (read || len(boards) > len(o.Administrators)+1) {
			o.Administrators = nil
			for _, b := range boards[1:] {
				o.Administrators = append(o.Administrators, b.entry)
			}
		}
	}
	return &whole
}
