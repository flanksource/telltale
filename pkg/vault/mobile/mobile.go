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
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
)

// Key is one of the two that the app keeps.
type Key int

const (
	// SignKey signs what the phone states, and each read of a ledger. It must not
	// ask for a face: one approval uses it many times.
	SignKey Key = iota
	// ShareKey opens the phone's share, once for each approval.
	ShareKey
)

// Use has the app sign a SHA-256 digest with SignKey, or agree on a secret with
// an uncompressed P-256 point with ShareKey.
type Use func(key Key, in []byte) ([]byte, error)

// Identity is who the phone is. Its keys are the public halves.
type Identity struct {
	// Name is organization/name.
	Name     string `json:"name"`
	SignKey  []byte `json:"signKey"`
	ShareKey []byte `json:"shareKey"`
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
	// ID is of a request, or organization/name of a member to suspend.
	ID     string `json:"id,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Enrol is the phone, for attest.
	Enrol *vault.Member `json:"enrol,omitempty"`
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
	switch r.Op {
	case "attest":
		if r.Enrol == nil {
			return nil, errors.New("attest needs who to enrol")
		}
		return r.Enrol.ClientDataHash()
	case "join":
		return r.Identity.join()
	}
	node, share, err := r.Identity.open(use)
	if err != nil {
		return nil, err
	}
	switch r.Op {
	case "log":
		return client.Overview(ctx, node)
	case "show":
		return client.Show(ctx, node, r.ID)
	case "approve":
		return nil, client.Approve(ctx, node, &http.Client{Timeout: 30 * time.Second}, share, r.ID)
	case "refuse":
		return nil, client.Refuse(ctx, node, r.ID, r.Reason)
	case "suspend":
		return nil, client.Suspend(ctx, node, r.ID, r.Reason)
	}
	return nil, fmt.Errorf("there is no operation %q", r.Op)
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
	statement, _, err := state.Authenticate(vault.Signer{Name: i.Name}.Organization(), &draft.Signed)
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
	public, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), i.SignKey)
	if err != nil {
		return nil, nil, err
	}
	share, err := ecdh.P256().NewPublicKey(i.ShareKey)
	if err != nil {
		return nil, nil, err
	}
	node, err := vault.NewNode(vault.NodeOptions{Network: network, Signer: vault.Signer{Name: i.Name, Key: &signer{public, use}}, Member: member, Directory: i.Directory})
	return node, &exchanger{share, use}, err
}

type signer struct {
	public *ecdsa.PublicKey
	use    Use
}

func (s *signer) Public() crypto.PublicKey { return s.public }

func (s *signer) Sign(_ io.Reader, digest []byte, options crypto.SignerOpts) ([]byte, error) {
	if options.HashFunc() != crypto.SHA256 {
		return nil, errors.New("the Secure Enclave signs SHA-256 digests")
	}
	return s.use(SignKey, digest)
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
