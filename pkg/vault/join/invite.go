package join

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// ErrWords is when the other side does not know the words, or somebody changed
// what was sent. The invite is of no more use.
var ErrWords = errors.New("the words do not match, so this invite is over: ask for a new one")

// Message is one of the three, in order, that a mailbox takes once each.
type Message int

const (
	// Hello is the device's, Welcome the administrator's answer, and Answer the
	// device's keys.
	Hello Message = iota + 1
	Welcome
	Answer
)

// Mailbox carries messages between the two. Nobody has to trust it. Receive
// waits until there is one.
type Mailbox interface {
	Send(ctx context.Context, m Message, body []byte) error
	Receive(ctx context.Context, m Message) ([]byte, error)
}

type hello struct {
	Session []byte `json:"session"`
	Share   share  `json:"share"`
}

type welcome struct {
	Share  share  `json:"share"`
	Tag    []byte `json:"tag"`
	Sealed []byte `json:"sealed"`
}

type answer struct {
	Tag    []byte `json:"tag"`
	Sealed []byte `json:"sealed"`
}

// Invitation is what an administrator tells a device: who it will be, and the
// network that it joins.
type Invitation struct {
	Organization string        `json:"organization"`
	Name         string        `json:"name"`
	Person       string        `json:"person"`
	Network      vault.Network `json:"network"`
	// Administrator is there for somebody who is to sign for the organization, and not
	// for a device that holds shares.
	Administrator bool `json:"administrator,omitempty"`
}

// Newcomer is who joins, for administrators to sign. It is one of the two.
type Newcomer struct {
	Member        *vault.Member        `json:"member,omitempty"`
	Administrator *vault.Administrator `json:"administrator,omitempty"`
}

// Digest is what a hub knows a newcomer by.
func (n *Newcomer) Digest() (string, error) {
	if n.Administrator != nil {
		return n.Administrator.Digest()
	}
	if n.Member == nil {
		return "", errors.New("nobody joins")
	}
	return n.Member.Digest()
}

// check is for the device, that this is the vault it was looking for.
func (i *Invitation) check(p Place) error {
	if err := i.Network.Validate(); err != nil {
		return err
	}
	_, name, err := ledger.ParseOrigin(p.Ledger)
	if err != nil {
		return err
	}
	o := i.Network.Find(name)
	if o == nil || i.Organization != name || o.Ledger.Origin != p.Ledger || o.Ledger.Genesis != p.Genesis {
		return fmt.Errorf("the invite is to another vault than %s", p.Ledger)
	}
	return nil
}

// fits checks that a newcomer is who was invited, with evidence for its keys.
func (i *Invitation) fits(n *Newcomer, at time.Time) error {
	if (n.Member == nil) == (n.Administrator == nil) || i.Administrator != (n.Administrator != nil) {
		return errors.New("the other side is not what was invited: one is a device, and the other an administrator")
	}
	if a := n.Administrator; a != nil {
		if a.Name != i.Name || a.Person != i.Person {
			return fmt.Errorf("the other side says that it is %s of %q, and %s of %q was invited", a.Name, a.Person, i.Name, i.Person)
		}
		return a.Check(i.Network.Find(i.Organization).Ledger.Origin)
	}
	m := n.Member
	if m.Organization != i.Organization || m.Name != i.Name || m.Person != i.Person || m.Role != vault.RoleDevice {
		return fmt.Errorf("the device says that it is %s %s of %q, and %s/%s of %q was invited", m.Role, m.ID(), m.Person, i.Organization, i.Name, i.Person)
	}
	return i.Network.CheckMember(m, at)
}

// The directions of a session, each with a key for its one message.
const (
	fromAdmin  = "administrator"
	fromDevice = "device"
)

func cipherOf(key, sid []byte, direction string) (cipher.AEAD, error) {
	secret, err := hkdf.Key(sha256.New, key, sid, "telltale vault join v1 "+direction, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func seal(key, sid []byte, direction string, value any) ([]byte, error) {
	text, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	aead, err := cipherOf(key, sid, direction)
	if err != nil {
		return nil, err
	}
	// The key is for this message alone, so the nonce need not differ.
	return aead.Seal(nil, make([]byte, aead.NonceSize()), text, nil), nil
}

func open(key, sid []byte, direction string, sealed []byte, into any) error {
	aead, err := cipherOf(key, sid, direction)
	if err != nil {
		return err
	}
	text, err := aead.Open(nil, make([]byte, aead.NonceSize()), sealed, nil)
	if err != nil {
		return ErrWords
	}
	return decode(text, into)
}

func decode(text []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return fmt.Errorf("the other side's message: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("the other side's message has more after it")
	}
	return nil
}

func send(ctx context.Context, box Mailbox, m Message, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return box.Send(ctx, m, body)
}

func receive(ctx context.Context, box Mailbox, m Message, into any) error {
	body, err := box.Receive(ctx, m)
	if err != nil {
		return err
	}
	return decode(body, into)
}

// Invite waits for somebody who knows the words, and gives who they are for
// administrators to sign. Whoever heard the words could be first, so ask the
// person whether their device joined before anybody signs.
func Invite(ctx context.Context, box Mailbox, p Place, w Words, invitation Invitation, now func() time.Time) (*Newcomer, error) {
	if err := invitation.check(p); err != nil {
		return nil, err
	}
	var first hello
	if err := receive(ctx, box, Hello, &first); err != nil {
		return nil, err
	}
	e := newExchange(w.password(), p.channel(w[0]), first.Session, nil)
	key, err := e.key(first.Share, false)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	reply := welcome{Share: e.own, Tag: tag(key, first.Session, e.own)}
	if reply.Sealed, err = seal(key, first.Session, fromAdmin, invitation); err != nil {
		return nil, err
	}
	if err := send(ctx, box, Welcome, reply); err != nil {
		return nil, err
	}
	var last answer
	if err := receive(ctx, box, Answer, &last); err != nil {
		return nil, err
	}
	if !hmac.Equal(last.Tag, tag(key, first.Session, first.Share)) {
		return nil, ErrWords
	}
	var newcomer Newcomer
	if err := open(key, first.Session, fromDevice, last.Sealed, &newcomer); err != nil {
		return nil, err
	}
	return &newcomer, invitation.fits(&newcomer, now())
}
