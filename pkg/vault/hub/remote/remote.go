// Package remote is how people, devices and access brokers use a hub. Nothing that
// a hub says is believed: what counts is signed, and checked by the ledgers.
package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/hub/wire"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// invitesLast is how long a device has to join.
const invitesLast = 10 * time.Minute

// Hub is one that somebody uses who is known at their organization.
type Hub struct {
	URL  string
	HTTP *http.Client
	Node *vault.Node
}

// Error is what a hub refused.
type Error struct {
	Status int
	Reason string
}

func (e *Error) Error() string { return "the hub: " + e.Reason }

func check(address string, environment ledger.Environment) error {
	u, err := url.Parse(address)
	if err != nil {
		return err
	}
	if u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || environment != ledger.Test) {
		return fmt.Errorf("%q is not the https address of a hub", address)
	}
	return nil
}

func do(ctx context.Context, client *http.Client, method, address, secret string, body []byte, into any) error {
	request, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if secret != "" {
		request.Header.Set("Authorization", "Bearer "+secret)
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	text, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		var failure wire.Failure
		if json.Unmarshal(text, &failure) != nil || failure.Error == "" {
			failure.Error = "status " + strconv.Itoa(response.StatusCode)
		}
		return &Error{response.StatusCode, failure.Error}
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(text, into)
}

// say signs something for the hub, and reads its answer.
func (h Hub) say(ctx context.Context, kind vault.Kind, body, into any) error {
	if err := check(h.URL, h.Node.Network.Environment()); err != nil {
		return err
	}
	signed, err := vault.NewSigned(kind, h.Node.Origin(), h.Node.Now(), nil, body)
	if err != nil {
		return err
	}
	if err := signed.Sign(h.Node.Signer); err != nil {
		return err
	}
	text, err := json.Marshal(signed)
	if err != nil {
		return err
	}
	return do(ctx, h.HTTP, http.MethodPost, h.at(wire.Statements), "", text, into)
}

func (h Hub) at(path string) string { return strings.TrimSuffix(h.URL, "/") + path }

// Connect has the hub follow the ledgers of the network. The member that it gives
// is for administrators to enrol, which is what lets it read.
func (h Hub) Connect(ctx context.Context) (*vault.Member, error) {
	var connected wire.Connected
	if err := h.say(ctx, vault.KindConnect, wire.Connect{Network: *h.Node.Network}, &connected); err != nil {
		return nil, err
	}
	m := connected.Member
	if m.Role != vault.RoleHub || m.Organization != h.Node.Signer.Organization() {
		return nil, fmt.Errorf("the hub wants to be %s %s, and not a hub of %s", m.Role, m.ID(), h.Node.Signer.Organization())
	}
	return &m, nil
}

// Share leaves a draft for others to sign, or adds signatures to it. It gives the
// draft with all of those that the hub has.
func (h Hub) Share(ctx context.Context, signed *vault.Signed) (*vault.Signed, error) {
	var shared wire.Draft
	if err := h.say(ctx, vault.KindDraft, wire.Draft{Signed: *signed}, &shared); err != nil {
		return nil, err
	}
	if !bytes.Equal(shared.Signed.Payload, signed.Payload) {
		return nil, errors.New("the hub gave another draft back")
	}
	return &shared.Signed, nil
}

// Fetch is what waits, and the network as administrators last changed it.
func (h Hub) Fetch(ctx context.Context) (*wire.Fetched, error) {
	var fetched wire.Fetched
	return &fetched, h.say(ctx, vault.KindFetch, wire.Fetch{}, &fetched)
}

// Watch has a device get what waits for this administrator.
func (h Hub) Watch(ctx context.Context, device string) error {
	return h.say(ctx, vault.KindWatch, wire.Watch{Device: device}, nil)
}

// Webhook has an address get the organization's notifications.
func (h Hub) Webhook(ctx context.Context, address string) error {
	return h.say(ctx, vault.KindWebhook, wire.Webhook{URL: address}, nil)
}

// Address is where Apple reaches this device.
func (h Hub) Address(ctx context.Context, token string) error {
	return h.say(ctx, vault.KindAddress, wire.Address{Token: token}, nil)
}

// Alert has people look at a grant of an access broker.
func (h Hub) Alert(ctx context.Context, grant string, people []string) error {
	return h.say(ctx, vault.KindAlert, wire.Alert{Grant: grant, People: people}, nil)
}

// Place is this organization's vault, for a device that joins.
func (h Hub) Place() join.Place {
	trust := h.Node.Network.Find(h.Node.Signer.Organization()).Ledger
	return join.Place{Hub: h.URL, Ledger: trust.Origin, Genesis: trust.Genesis}
}

// Invite waits for a device that knows the words, and gives the member that it
// wants to be. Ready is called once a device can use the words.
func (h Hub) Invite(ctx context.Context, words join.Words, invitation join.Invitation, ready func() error) (*vault.Member, error) {
	until := h.Node.Now().Add(invitesLast)
	var box wire.Box
	if err := h.say(ctx, vault.KindInvite, wire.Invite{Word: words[0], Until: until}, &box); err != nil {
		return nil, err
	}
	if err := ready(); err != nil {
		return nil, err
	}
	ctx, stop := context.WithTimeout(ctx, invitesLast)
	defer stop()
	return join.Invite(ctx, &mailbox{client: h.HTTP, url: h.at(wire.Boxes), box: box}, h.Place(), words, invitation, h.Node.Now)
}

// Join is a device's side of Invite.
func Join(ctx context.Context, client *http.Client, place join.Place, words join.Words, make func(context.Context, join.Invitation) (*vault.Member, error)) (*join.Invitation, error) {
	if err := place.Check(); err != nil {
		return nil, err
	}
	ctx, stop := context.WithTimeout(ctx, invitesLast)
	defer stop()
	base := strings.TrimSuffix(place.Hub, "/")
	return join.Join(ctx, &mailbox{client: client, url: base + wire.Boxes, first: base + wire.Join, ledger: place.Ledger, word: words[0]}, place, words, make)
}

// Enrolment asks how far the enrolment of a device is. When it is there, the device
// has checked that enough administrators signed it as it is.
func Enrolment(ctx context.Context, client *http.Client, place join.Place, network *vault.Network, member *vault.Member) (*wire.Enrolment, error) {
	digest, err := member.Digest()
	if err != nil {
		return nil, err
	}
	var answer wire.Enrolment
	if err := do(ctx, client, http.MethodGet, strings.TrimSuffix(place.Hub, "/")+wire.Members+"/"+digest+"?"+url.Values{"ledger": {place.Ledger}}.Encode(), "", nil, &answer); err != nil {
		return nil, err
	}
	if answer.Signed == nil {
		return &answer, nil
	}
	state, err := vault.NewState(network, nil)
	if err != nil {
		return nil, err
	}
	return &answer, state.Joined(member, answer.Signed)
}

// mailbox is an invite's at a hub.
type mailbox struct {
	client *http.Client
	url    string
	box    wire.Box
	// first is where a device says hello, to a ledger and a word.
	first, ledger, word string
}

func (m *mailbox) at(number join.Message) string {
	return m.url + "/" + m.box.ID + "/" + strconv.Itoa(int(number))
}

func (m *mailbox) Send(ctx context.Context, number join.Message, body []byte) error {
	if number != join.Hello {
		return do(ctx, m.client, http.MethodPut, m.at(number), m.box.Secret, body, nil)
	}
	hello, err := json.Marshal(wire.Hello{Ledger: m.ledger, Word: m.word, Body: body})
	if err != nil {
		return err
	}
	return do(ctx, m.client, http.MethodPost, m.first, "", hello, &m.box)
}

func (m *mailbox) Receive(ctx context.Context, number join.Message) ([]byte, error) {
	for {
		var got struct {
			Body []byte `json:"body"`
		}
		if err := do(ctx, m.client, http.MethodGet, m.at(number), m.box.Secret, nil, &got); err != nil {
			if ctx.Err() != nil {
				return nil, errors.New("the invite is over, and nobody answered")
			}
			return nil, err
		}
		if got.Body != nil {
			return got.Body, nil
		}
	}
}
