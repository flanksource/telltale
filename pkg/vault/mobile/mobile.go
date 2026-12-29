// Package mobile is a person's side of a vault for a phone's app. A phone can't
// run the telltale command, so the app calls Do with what that command would be
// told. The app keeps the keys, and uses them when it is asked to.
package mobile

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
)

// Key is one use of the keys that the app keeps.
type Key int

const (
	// SignKey signs what the phone states. It needs a face, which can be the same one
	// that opened the share.
	SignKey Key = iota
	// ShareKey opens the phone's share, once for each approval.
	ShareKey
	// ReadKey signs each read of a ledger. It must not ask for a face.
	ReadKey
	// HourKey is the key of SignKey, to let ReadKey read for an hour. It needs a face of
	// its own, since what is approved after it is not known yet.
	HourKey
	// AdminKey signs for the organization, and needs a face.
	AdminKey
	// AdminHourKey is the key of AdminKey, to let ReadKey read for an hour. To create a
	// vault, both can be with the same face.
	AdminHourKey
)

// web is how the phone reaches a hub or a ledger.
var web = &http.Client{Timeout: 30 * time.Second}

// Each request leaves time for somebody to look at their phone, and one that waits for
// another person lasts as long as an invite.
const (
	longest       = 2 * time.Minute
	longestInvite = 11 * time.Minute
)

// Use has the app agree on a secret with an uncompressed P-256 point with ShareKey, or
// sign a SHA-256 digest with any other.
type Use func(key Key, in []byte) ([]byte, error)

// Identity is who the phone is. Its keys are the public halves.
type Identity struct {
	// Name is organization/name. It is empty for a phone that only administers.
	Name     string `json:"name"`
	SignKey  []byte `json:"signKey"`
	ShareKey []byte `json:"shareKey"`
	// ReadKey is not enrolled: SignKey vouches for it each hour.
	ReadKey []byte `json:"readKey"`
	// Administrator is organization/name of who AdminKey signs as, or empty.
	Administrator string `json:"administrator,omitempty"`
	AdminKey      []byte `json:"adminKey,omitempty"`
	// Hub is the address of the vault's hub, if it has one.
	Hub string `json:"hub,omitempty"`
	// Network is a file as `--identity` settings have it, and Member one that
	// `telltale vault sign` printed.
	Network string `json:"network"`
	Member  string `json:"member"`
	// Directory keeps the copies of the ledgers.
	Directory string `json:"directory"`
}

// Request is one thing for Do.
type Request struct {
	Op       string   `json:"op"`
	Identity Identity `json:"identity"`
	// ID is of a request or a draft, organization/name of a member to suspend, or the
	// name of somebody to invite.
	ID     string `json:"id,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Enrol is the phone, for attest and create.
	Enrol *vault.Member `json:"enrol,omitempty"`
	// Link is what somebody scanned, for claim and meet.
	Link string `json:"link,omitempty"`
	// Emulated has a test vault take a simulator for a phone.
	Emulated *vault.Emulated `json:"emulated,omitempty"`
	// Hub and Organization are for meet with Words, where nobody scans a link.
	Hub          string `json:"hub,omitempty"`
	Organization string `json:"organization,omitempty"`
	// Words and Person are of who is invited.
	Words  string `json:"words,omitempty"`
	Person string `json:"person,omitempty"`
	// Change is of who administers. Invite looks only at how many have to sign.
	Change *client.Administration `json:"change,omitempty"`
}

// Joined is what the phone joined.
type Joined struct {
	Environment   string   `json:"environment"`
	Organizations []string `json:"organizations"`
}

// Do answers with {"value": …} or {"error": "…"}.
func Do(ctx context.Context, request []byte, use Use) []byte {
	value, err := do(ctx, request, use)
	answer := map[string]any{"value": value}
	if err != nil {
		answer = map[string]any{"error": err.Error()}
	}
	text, err := json.Marshal(answer)
	if err != nil {
		text, _ = json.Marshal(map[string]string{"error": err.Error()})
	}
	return text
}

func do(ctx context.Context, text []byte, use Use) (any, error) {
	var r Request
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return nil, fmt.Errorf("what the app asked: %w", err)
	}
	last := longest
	if r.Op == "invite" || r.Op == "meet" {
		last = longestInvite
	}
	ctx, stop := context.WithTimeout(ctx, last)
	defer stop()
	switch r.Op {
	case "claim":
		return r.Identity.claim(ctx, r.Link)
	case "create":
		return r.Identity.create(ctx, r.Enrol, r.Emulated, use)
	case "administrators":
		return r.Identity.administrators(ctx, use)
	case "words":
		return r.Identity.words()
	case "invite":
		return r.Identity.invite(ctx, r, use)
	case "review":
		return r.Identity.review(ctx, r.Change, use)
	case "administer":
		return r.Identity.administer(ctx, r.Change, use)
	case "meet":
		return r.Identity.meet(ctx, r, use)
	case "unjoin":
		return nil, r.Identity.unjoin()
	case "joined":
		return r.Identity.joined(ctx)
	case "drafts":
		return r.Identity.drafts(ctx, use)
	case "sign":
		return r.Identity.sign(ctx, r.ID, use)
	case "attest":
		if r.Enrol == nil {
			return nil, errors.New("attest needs who to enrol")
		}
		return r.Enrol.ClientDataHash()
	case "join":
		return r.Identity.join()
	}
	node, share, err := r.Identity.whole(use)
	if err != nil {
		return nil, err
	}
	switch r.Op {
	case "log":
		return client.Overview(ctx, node)
	case "show":
		return client.Show(ctx, node, r.ID)
	case "approve":
		if share == nil {
			return nil, errors.New("this phone only administers the vault, and holds no share")
		}
		return nil, client.Approve(ctx, node, web, share, r.ID)
	case "refuse":
		return nil, client.Refuse(ctx, node, r.ID, r.Reason)
	case "suspend":
		return nil, client.Suspend(ctx, node, r.ID, r.Reason)
	}
	return nil, fmt.Errorf("there is no operation %q", r.Op)
}

// whole is this phone as a device with a share, or as an administrator without one.
func (i Identity) whole(use Use) (*vault.Node, *exchanger, error) {
	if i.Name != "" {
		return i.open(use)
	}
	node, err := i.reader(use)
	return node, nil, err
}

// load reads the two files, and checks that administrators enrolled this phone
// with the keys that it has.
func (i Identity) load() (*vault.Network, *vault.Signed, error) {
	network, err := vault.LoadNetwork(i.Network)
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(i.Member)
	if err != nil {
		return nil, nil, err
	}
	var draft client.Draft
	if err := json.Unmarshal(data, &draft); err != nil {
		return nil, nil, fmt.Errorf("what administrators signed: %w", err)
	}
	state, err := vault.NewState(network, nil)
	if err != nil {
		return nil, nil, err
	}
	statement, err := state.Vouched(vault.Signer{Name: i.Name}.Organization(), &draft.Signed)
	if err != nil {
		return nil, nil, err
	}
	var member vault.Member
	if err := statement.Read(vault.KindMember, &member); err != nil {
		return nil, nil, err
	}
	if member.ID() != i.Name {
		return nil, nil, fmt.Errorf("administrators signed %s, and this phone is %s", member.ID(), i.Name)
	}
	if !bytes.Equal(member.SignKey, i.SignKey) || !bytes.Equal(member.ShareKey, i.ShareKey) {
		return nil, nil, fmt.Errorf("administrators signed other keys for %s than this phone has", i.Name)
	}
	return network, &draft.Signed, nil
}

func (i Identity) join() (*Joined, error) {
	network, _, err := i.load()
	if err != nil {
		return nil, err
	}
	return &Joined{Environment: string(network.Environment()), Organizations: network.Everybody()}, nil
}

func (i Identity) open(use Use) (*vault.Node, *exchanger, error) {
	network, member, err := i.load()
	if err != nil {
		return nil, nil, err
	}
	sign, err := newSigner(i.SignKey, SignKey, use)
	if err != nil {
		return nil, nil, err
	}
	hour, err := newSigner(i.SignKey, HourKey, use)
	if err != nil {
		return nil, nil, err
	}
	share, err := ecdh.P256().NewPublicKey(i.ShareKey)
	if err != nil {
		return nil, nil, err
	}
	node, err := i.node(network, vault.Signer{Name: i.Name, Key: sign}, member, hour, "reading.json", use)
	return node, &exchanger{share, use}, err
}

// node reads with the phone's own reading key, for an hour after hour let it.
func (i Identity) node(network *vault.Network, signer vault.Signer, member *vault.Signed, hour crypto.Signer, file string, use Use) (*vault.Node, error) {
	read, err := newSigner(i.ReadKey, ReadKey, use)
	if err != nil {
		return nil, fmt.Errorf("the key that reads: %w", err)
	}
	return vault.NewNode(vault.NodeOptions{Network: network, Signer: signer, Member: member, Directory: i.Directory, Client: web,
		ReadHourly: &vault.ReadHourly{Key: hour, Kept: &reading{filepath.Join(i.Directory, file), read}}})
}

// reading keeps what lets the phone's own reading key read, for the next call.
type reading struct {
	path string
	key  crypto.Signer
}

func (r *reading) New() (crypto.Signer, error) { return r.key, nil }

// Load takes a damaged one for none: the app then asks for a face again.
func (r *reading) Load() (crypto.Signer, *vault.Reading, error) {
	data, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	point, err := vault.Point(r.key.Public())
	if err != nil {
		return nil, nil, err
	}
	var kept vault.Reading
	if json.Unmarshal(data, &kept) != nil || !bytes.Equal(kept.Key, point) {
		return nil, nil, nil
	}
	return r.key, &kept, nil
}

func (r *reading) Save(kept *vault.Reading) error {
	return keep(r.path, kept)
}

type signer struct {
	public *ecdsa.PublicKey
	key    Key
	use    Use
}

func newSigner(point []byte, key Key, use Use) (*signer, error) {
	public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
	return &signer{public, key, use}, err
}

func (s *signer) Public() crypto.PublicKey { return s.public }

func (s *signer) Sign(_ io.Reader, digest []byte, options crypto.SignerOpts) ([]byte, error) {
	if options.HashFunc() != crypto.SHA256 {
		return nil, errors.New("the Secure Enclave signs SHA-256 digests")
	}
	return s.use(s.key, digest)
}

type exchanger struct {
	public *ecdh.PublicKey
	use    Use
}

func (e *exchanger) PublicKey() *ecdh.PublicKey { return e.public }
func (e *exchanger) Curve() ecdh.Curve          { return ecdh.P256() }

func (e *exchanger) ECDH(remote *ecdh.PublicKey) ([]byte, error) {
	return e.use(ShareKey, remote.Bytes())
}
