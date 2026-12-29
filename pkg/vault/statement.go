// Package vault keeps secrets that no single machine, cloud account,
// administrator or organization can open. What its members state is signed, and
// recorded in the organizations' ledgers. State is what follows from that.
package vault

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Kind is what a statement says.
type Kind string

const (
	KindGenesis     Kind = "genesis"
	KindMember      Kind = "member"
	KindSuspend     Kind = "suspend"
	KindPolicy      Kind = "policy"
	KindEnvelope    Kind = "envelope"
	KindRequest     Kind = "request"
	KindOffer       Kind = "offer"
	KindRelease     Kind = "release"
	KindRefusal     Kind = "refusal"
	KindUse         Kind = "use"
	KindResult      Kind = "result"
	KindObservation Kind = "observation"
	KindTrip        Kind = "trip"
	KindClear       Kind = "clear"
	// KindAdministrators changes who administers an organization.
	KindAdministrators Kind = "administrators"
	// KindChallenge is an observer's to a vault, and in no ledger.
	KindChallenge Kind = "challenge"

	// What follows is for a hub, and in no ledger.

	// KindConnect has a hub follow an organization's network.
	KindConnect Kind = "connect"
	// KindInvite opens a mailbox for one device to join by.
	KindInvite Kind = "invite"
	// KindAddress is where a device gets its notifications.
	KindAddress Kind = "address"
	// KindWebhook is where an organization gets them.
	KindWebhook Kind = "webhook"
	// KindWatch has a device get those of an administrator.
	KindWatch Kind = "watch"
	// KindAlert is an access broker's, for people to look at a grant.
	KindAlert Kind = "alert"
	// KindNetwork is a network that administrators changed.
	KindNetwork Kind = "network"
	// KindDraft leaves a statement for other administrators to sign, or adds a
	// signature to one that is there.
	KindDraft Kind = "draft"
	// KindFetch asks for what waits for somebody.
	KindFetch Kind = "fetch"
)

// Unrecorded are the kinds that no ledger takes once it has begun.
var Unrecorded = []Kind{KindGenesis, KindChallenge, KindConnect, KindInvite, KindAddress, KindWebhook, KindWatch, KindAlert, KindNetwork, KindDraft, KindFetch}

// Statement is what somebody signs. Ledger is the origin of the one that it is
// for, so that it counts in no other. Audience are the organizations that get to
// read it, so that whoever runs the ledger cannot leave one out.
type Statement struct {
	Kind     Kind            `json:"kind"`
	Ledger   string          `json:"ledger"`
	Audience []string        `json:"audience"`
	At       time.Time       `json:"at"`
	Nonce    []byte          `json:"nonce"`
	Body     json.RawMessage `json:"body"`
}

// entry is what a ledger gets of a signed statement.
func (s *Signed) entry() (ledger.Entry, error) {
	statement, err := s.Statement()
	if err != nil {
		return ledger.Entry{}, err
	}
	content, err := json.Marshal(s)
	return ledger.NewEntry(statement.Audience, content), err
}

// recordedIn checks that an entry is for the readers that the statement in it is
// for.
func (s *Statement) recordedIn(e ledger.Entry) error {
	if !slices.Equal(e.Audience, s.Audience) {
		return fmt.Errorf("the %s is recorded for %s to read, and was signed for %s", s.Kind, strings.Join(e.Audience, ", "), strings.Join(s.Audience, ", "))
	}
	return nil
}

// KindOf is what the statement in an entry says.
func KindOf(e ledger.Entry) (Kind, error) {
	var signed Signed
	if err := decode(e.Content, &signed); err != nil {
		return "", err
	}
	statement, err := signed.Statement()
	if err != nil {
		return "", err
	}
	return statement.Kind, nil
}

// Signed is a statement and who signed it. Signatures cover Payload as it is, so
// that nobody has to write it the same way again.
type Signed struct {
	Payload    []byte      `json:"payload"`
	Signatures []Signature `json:"signatures"`
}

// Signature is one of somebody named organization/name.
type Signature struct {
	By    string `json:"by"`
	Value []byte `json:"value"`
}

// Signer signs as somebody, with a P-256 key that can be in hardware.
type Signer struct {
	Name string
	Key  crypto.Signer
}

// Organization is that of the signer.
func (s Signer) Organization() string {
	organization, _, _ := strings.Cut(s.Name, "/")
	return organization
}

// Point is a P-256 key as members are known by.
func Point(key crypto.PublicKey) ([]byte, error) {
	public, ok := key.(*ecdsa.PublicKey)
	if !ok || public.Curve != elliptic.P256() {
		return nil, fmt.Errorf("a signing key is on P-256, not a %T", key)
	}
	return public.Bytes()
}

// NewSigned makes a statement that nobody has signed yet, for its own organization
// and others to read.
func NewSigned(kind Kind, origin string, at time.Time, others []string, body any) (*Signed, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	_, organization, err := ledger.ParseOrigin(origin)
	if err != nil {
		return nil, err
	}
	audience := append([]string{organization}, others...)
	slices.Sort(audience)
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	payload, err := json.Marshal(Statement{Kind: kind, Ledger: origin, Audience: slices.Compact(audience), At: at.UTC().Truncate(time.Millisecond), Nonce: nonce, Body: raw})
	return &Signed{Payload: payload}, err
}

func signedHash(purpose string, payload []byte) []byte {
	sum := sha256.Sum256(append([]byte("telltale vault "+purpose+" v1\n"), payload...))
	return sum[:]
}

// Sign adds a signature.
func (s *Signed) Sign(signer Signer) error {
	value, err := signer.Key.Sign(rand.Reader, signedHash("statement", s.Payload), crypto.SHA256)
	if err != nil {
		return fmt.Errorf("sign as %s: %w", signer.Name, err)
	}
	s.Signatures = append(s.Signatures, Signature{By: signer.Name, Value: value})
	return nil
}

func verifyPoint(point []byte, purpose string, payload, signature []byte) bool {
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
	return err == nil && ecdsa.VerifyASN1(key, signedHash(purpose, payload), signature)
}

// ID names a statement by its content.
func (s *Signed) ID() string {
	sum := sha256.Sum256(s.Payload)
	return hex.EncodeToString(sum[:])
}

// Statement reads what was signed.
func (s *Signed) Statement() (*Statement, error) {
	var statement Statement
	if err := decode(s.Payload, &statement); err != nil {
		return nil, fmt.Errorf("a statement: %w", err)
	}
	return &statement, nil
}

// Read decodes the body, which has to be of a kind.
func (s *Statement) Read(kind Kind, into any) error {
	if s.Kind != kind {
		return fmt.Errorf("that is a %s, not a %s", s.Kind, kind)
	}
	if err := decode(s.Body, into); err != nil {
		return fmt.Errorf("a %s: %w", kind, err)
	}
	return nil
}

// decode refuses fields that this version does not know, since they could say
// something that it would have to refuse.
func decode(data []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("there is more after it")
	}
	return nil
}
