package mobile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/hub/remote"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Administration is who administers the vault, and what to say about that.
type Administration struct {
	Organization string   `json:"organization"`
	Admins       []Admin  `json:"admins"`
	Need         int      `json:"need"`
	Cautions     []string `json:"cautions,omitempty"`
}

// Admin is one of them. Me is the one of this phone.
type Admin struct {
	Name   string `json:"name"`
	Person string `json:"person"`
	Me     bool   `json:"me,omitempty"`
}

// Words are what somebody says to a person who joins. Link is the same for a QR code.
type Words struct {
	Words string `json:"words"`
	Link  string `json:"link"`
}

// Met is who this phone will be, once enough administrators signed.
type Met struct {
	Administrator string `json:"administrator"`
	Person        string `json:"person"`
	Hub           string `json:"hub"`
	Environment   string `json:"environment"`
}

// Joining is how far that is.
type Joining struct {
	Met
	Has    int  `json:"has"`
	Need   int  `json:"need"`
	Joined bool `json:"joined"`
}

// Review is what a change of who administers would do, before anybody signs it.
type Review struct {
	Changes  []string `json:"changes"`
	Cautions []string `json:"cautions,omitempty"`
}

// Changed is what came of a change.
type Changed struct {
	remote.Outcome
	Cautions []string `json:"cautions,omitempty"`
}

// Draft waits for a signature of this phone. The app shows Changes and Cautions.
type Draft struct {
	remote.Waiting
	Cautions []string `json:"cautions,omitempty"`
	// CanSign is false for what a phone can't show well enough, which telltale vault sign
	// can, and for what does not hold.
	CanSign bool `json:"canSign"`
}

// joining is an administrator who waits for the others.
type joining struct {
	Place         join.Place `json:"place"`
	join.Newcomer `json:",inline"`
	Network       vault.Network `json:"network"`
}

func (i Identity) joining() string { return filepath.Join(i.Directory, "joining.json") }

func (j *joining) met() Met {
	_, organization, _ := ledger.ParseOrigin(j.Place.Ledger)
	return Met{Administrator: organization + "/" + j.Administrator.Name, Person: j.Administrator.Person, Hub: j.Place.Hub, Environment: string(j.Network.Environment())}
}

// newcomer has who answered the last invite, whom alone administer adds.
func (i Identity) newcomer() string { return filepath.Join(i.Directory, "newcomer.json") }

// administrator reads and signs with the key that administers.
func (i Identity) administrator(network *vault.Network, use Use) (*vault.Node, error) {
	if i.Administrator == "" {
		return nil, errors.New("this phone does not administer the vault")
	}
	sign, err := newSigner(i.AdminKey, AdminKey, use)
	if err != nil {
		return nil, fmt.Errorf("the key that administers: %w", err)
	}
	hour, err := newSigner(i.AdminKey, AdminHourKey, use)
	if err != nil {
		return nil, err
	}
	return i.node(network, vault.Signer{Name: i.Administrator, Key: sign}, nil, hour, "reading-administrator.json", use)
}

// atHub is this phone as an administrator, at its hub.
func (i Identity) atHub(use Use) (*remote.Hub, error) {
	if i.Hub == "" {
		return nil, errors.New("this phone knows no hub")
	}
	network, err := vault.LoadNetwork(i.Network)
	if err != nil {
		return nil, err
	}
	node, err := i.administrator(network, use)
	return &remote.Hub{URL: i.Hub, HTTP: web, Node: node}, err
}

// reader is this phone as whatever it is. A device goes on reading after somebody took
// its administrator out.
func (i Identity) reader(use Use) (*vault.Node, error) {
	if i.Name != "" {
		node, _, err := i.open(use)
		return node, err
	}
	network, err := vault.LoadNetwork(i.Network)
	if err != nil {
		return nil, err
	}
	return i.administrator(network, use)
}

func (i Identity) administrators(ctx context.Context, use Use) (*Administration, error) {
	node, err := i.reader(use)
	if err != nil {
		return nil, err
	}
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	is := state.Administration(i.organization())
	a := &Administration{Organization: i.organization(), Need: is.Need, Cautions: is.Cautions()}
	for _, admin := range is.Admins {
		a.Admins = append(a.Admins, Admin{Name: admin.Name, Person: admin.Person, Me: slices.Equal(admin.Key, i.AdminKey)})
	}
	return a, nil
}

// words makes new ones. Nobody can use them before invite.
func (i Identity) words() (*Words, error) {
	network, err := vault.LoadNetwork(i.Network)
	if err != nil {
		return nil, err
	}
	words, err := join.NewWords()
	if err != nil {
		return nil, err
	}
	trust := network.Find(i.organization()).Ledger
	return &Words{Words: words.String(), Link: join.Link(join.Place{Hub: i.Hub, Ledger: trust.Origin, Genesis: trust.Genesis}, words)}, nil
}

// invite waits for somebody who knows the words, and signs nothing about them. The app
// has to ask the person here whether it was them, before administer.
func (i Identity) invite(ctx context.Context, r Request, use Use) (*vault.Administrator, error) {
	words, err := join.ParseWords(r.Words)
	if err != nil {
		return nil, err
	}
	h, err := i.atHub(use)
	if err != nil {
		return nil, err
	}
	state, err := h.Node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	is := state.Administration(i.organization())
	if slices.ContainsFunc(is.Admins, func(a vault.Administrator) bool { return a.Name == r.ID }) {
		return nil, fmt.Errorf("%s administers already: choose another name", r.ID)
	}
	need := 0
	if r.Change != nil {
		need = r.Change.Need
	}
	if err := state.CheckNewcomer(i.organization(), vault.Administrator{Name: r.ID, Person: r.Person}, need); err != nil {
		return nil, err
	}
	newcomer, err := h.Invite(ctx, words, join.Invitation{Organization: i.organization(), Name: r.ID, Person: r.Person, Network: *h.Node.Network, Administrator: true}, func() error { return nil })
	if err != nil {
		return nil, err
	}
	return newcomer.Administrator, keep(i.newcomer(), newcomer.Administrator)
}

// review says what a change would do, for the app to show before it asks for a face.
func (i Identity) review(ctx context.Context, change *client.Administration, use Use) (*Review, error) {
	if change == nil {
		return nil, errors.New("review needs a change")
	}
	node, err := i.reader(use)
	if err != nil {
		return nil, err
	}
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	next, err := change.Next(state, vault.Signer{Name: i.Administrator})
	if err != nil {
		return nil, err
	}
	return &Review{Changes: next.Changes(state.Administration(i.organization())), Cautions: next.Cautions()}, nil
}

func (i Identity) administer(ctx context.Context, change *client.Administration, use Use) (*Changed, error) {
	if change == nil {
		return nil, errors.New("administer needs a change")
	}
	if change.Add != nil {
		answered, err := kept[vault.Administrator](i.newcomer())
		if err != nil {
			return nil, err
		}
		if answered == nil || !reflect.DeepEqual(answered, change.Add) {
			return nil, errors.New("that is not who answered the last invite")
		}
	}
	h, err := i.atHub(use)
	if err != nil {
		return nil, err
	}
	d, err := client.Administer(ctx, h.Node, *change)
	if err != nil {
		return nil, err
	}
	cautions, err := vault.Cautions(&d.Signed)
	if err != nil {
		return nil, err
	}
	outcome, err := h.Finish(ctx, &d.Signed)
	if err != nil {
		return nil, err
	}
	if change.Add != nil {
		err = os.Remove(i.newcomer())
	}
	return &Changed{*outcome, cautions}, err
}

// invited reads a link, or finds the vaults that somebody named with the words.
func invited(ctx context.Context, r Request) (places []join.Place, words join.Words, err error) {
	if r.Link != "" {
		place, words, err := join.ParseLink(r.Link)
		return []join.Place{place}, words, err
	}
	if words, err = join.ParseWords(r.Words); err != nil {
		return nil, words, err
	}
	places, err = remote.Places(ctx, web, r.Hub, r.Organization)
	return places, words, err
}

// meet is the other side of invite, for a phone with a key to administer. A phone that
// has the vault already, as a device, can do it too.
func (i Identity) meet(ctx context.Context, r Request, use Use) (met *Met, err error) {
	places, words, err := invited(ctx, r)
	if err != nil {
		return nil, err
	}
	for _, place := range places {
		met, err = i.meetAt(ctx, place, words, use)
		// The invite can be to the other vault of this name.
		if said := new(remote.Error); !errors.As(err, &said) || said.Status != http.StatusNotFound {
			return met, err
		}
	}
	return nil, err
}

func (i Identity) meetAt(ctx context.Context, place join.Place, words join.Words, use Use) (*Met, error) {
	if waits, err := exists(i.joining()); err != nil || waits {
		return nil, errors.Join(err, errors.New("this phone waits to administer a vault already: stop that first"))
	}
	before, err := i.network(place)
	if err != nil {
		return nil, err
	}
	if has, err := exists(i.creating()); err != nil || has && before == nil {
		return nil, errors.Join(err, errors.New("this phone is creating a vault: finish that first, or start over"))
	}
	key, err := newSigner(i.AdminKey, AdminKey, use)
	if err != nil {
		return nil, fmt.Errorf("the key that administers: %w", err)
	}
	var met Met
	_, err = remote.Join(ctx, web, place, words, func(_ context.Context, invited join.Invitation) (*join.Newcomer, error) {
		if !invited.Administrator {
			return nil, errors.New("those words are for a device, and not for an administrator")
		}
		a := &vault.Administrator{Name: invited.Name, Person: invited.Person, Key: i.AdminKey}
		if err := a.Accept(place.Ledger, key); err != nil {
			return nil, err
		}
		j := joining{Place: place, Newcomer: join.Newcomer{Administrator: a}, Network: invited.Network}
		met = j.met()
		return &j.Newcomer, keep(i.joining(), j)
	})
	if err != nil {
		return nil, err
	}
	return &met, nil
}

// network is the one that this phone has, which has to be of the same vault, or nil.
func (i Identity) network(place join.Place) (*vault.Network, error) {
	if has, err := exists(i.Network); err != nil || !has {
		return nil, err
	}
	network, err := vault.LoadNetwork(i.Network)
	if err != nil {
		return nil, err
	}
	_, organization, err := ledger.ParseOrigin(place.Ledger)
	if err != nil {
		return nil, err
	}
	own := i.organization()
	if o := network.Find(organization); own != "" && own != organization || o == nil || o.Ledger.Origin != place.Ledger || o.Ledger.Genesis != place.Genesis {
		return nil, errors.New("that invite is to another vault than this phone has")
	}
	return network, nil
}

// unjoin ends a wait to administer a vault. If the others sign only after that, and the
// app forgets the key, they have an administrator without one.
func (i Identity) unjoin() error {
	if err := os.Remove(i.joining()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// joined asks whether the others signed, and takes the vault if they did. It can be
// asked again until unjoin, which the app does once it has saved who it is.
func (i Identity) joined(ctx context.Context) (*Joining, error) {
	j, err := kept[joining](i.joining())
	if err != nil {
		return nil, err
	}
	if j == nil {
		return nil, errors.New("this phone does not wait to administer a vault")
	}
	if j.Administrator == nil || !bytes.Equal(j.Administrator.Key, i.AdminKey) {
		return nil, errors.New("this phone has another key than when it joined: stop that, and ask for new words")
	}
	before, err := i.network(j.Place)
	if err != nil {
		return nil, err
	}
	is, err := remote.Enrolment(ctx, web, j.Place, &j.Network, &j.Newcomer)
	if err != nil {
		return nil, err
	}
	if is.Signed == nil {
		return &Joining{Met: j.met(), Has: is.Has, Need: is.Need}, nil
	}
	network := is.Network
	if before != nil {
		// Whoever invited cannot change which other ledgers this phone believes.
		_, organization, err := ledger.ParseOrigin(j.Place.Ledger)
		if err != nil {
			return nil, err
		}
		own := vault.Network{Organizations: []vault.Organization{*network.Find(organization)}}
		if network, err = before.Add(&own); err != nil {
			return nil, err
		}
	}
	if err := keep(i.Network, network); err != nil {
		return nil, err
	}
	return &Joining{Met: j.met(), Has: is.Has, Need: is.Need, Joined: true}, nil
}

func (i Identity) drafts(ctx context.Context, use Use) ([]Draft, error) {
	h, err := i.atHub(use)
	if err != nil {
		return nil, err
	}
	fetched, err := h.Fetch(ctx)
	if err != nil {
		return nil, err
	}
	state, err := h.Node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	list := []Draft{}
	for n := range fetched.Drafts {
		signed := &fetched.Drafts[n]
		waiting, err := remote.NewWaiting(state, signed)
		if err != nil {
			return nil, err
		}
		can := i.canSign(state, signed) == nil
		cautions, err := vault.Cautions(signed)
		if err != nil {
			return nil, err
		}
		list = append(list, Draft{Waiting: *waiting, Cautions: cautions, CanSign: can})
	}
	return list, nil
}

// canSign finds why this phone should not sign a draft: it holds only with genuine
// signatures, and only a change of administrators can be shown whole.
func (i Identity) canSign(state *vault.State, signed *vault.Signed) error {
	statement, err := signed.Statement()
	if err != nil {
		return err
	}
	if statement.Kind != vault.KindAdministrators || statement.Ledger != ledger.Origin(state.Environment, i.organization()) {
		return fmt.Errorf("a phone can't show all of a %s for %s, so sign it with telltale vault sign", statement.Kind, statement.Ledger)
	}
	var next vault.Administrators
	if err := statement.Read(vault.KindAdministrators, &next); err != nil {
		return err
	}
	return errors.Join(state.Genuine(signed), state.CheckAdministrators(i.organization(), &next))
}

// sign adds this phone's signature to a draft that the app showed. The ID is the whole
// one, so that a hub can't put another draft in its place.
func (i Identity) sign(ctx context.Context, id string, use Use) (*remote.Outcome, error) {
	h, err := i.atHub(use)
	if err != nil {
		return nil, err
	}
	signed, err := h.Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if signed.ID() != id {
		return nil, errors.New("sign needs the whole ID of a draft")
	}
	state, err := h.Node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	if err := i.canSign(state, signed); err != nil {
		return nil, err
	}
	if err := signed.Sign(h.Node.Signer); err != nil {
		return nil, err
	}
	return h.Finish(ctx, signed)
}
