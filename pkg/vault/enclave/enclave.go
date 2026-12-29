// Package enclave uses P-256 keys in a Mac's Secure Enclave, through the helper
// in clients/apple.
package enclave

import (
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"errors"
	"io"
)

// Access is when a key can be used.
type Access string

const (
	// Person needs the finger that was enrolled when the key was made, each time.
	Person Access = "person"
	// Unlocked needs this Mac to be unlocked.
	Unlocked Access = "unlocked"
	// Service needs somebody to have logged in once since this Mac started.
	Service Access = "service"
)

// Key is one that only this Mac's Secure Enclave can use.
type Key struct {
	// Blob is the key, encrypted by the Secure Enclave.
	Blob   []byte `json:"blob"`
	Public []byte `json:"public"`
	// Fingers are those of the Mac when the key was made, as an opaque value, for a key
	// that needs one. Another one shows why the key ended.
	Fingers []byte `json:"fingers,omitempty"`
	// Reason is shown with the request for a finger.
	Reason string `json:"-"`
	// Touch has keys share one request for a finger. Without it, each use asks.
	Touch *Touch `json:"-"`
}

func (k *Key) ask(r request) (*response, error) {
	r.Key, r.Fingers, r.Reason = k.Blob, k.Fingers, k.Reason
	if k.Touch != nil {
		return k.Touch.ask(r)
	}
	return ask(r)
}

// Pair are a device's two keys.
type Pair struct {
	Sign  Key `json:"sign"`
	Share Key `json:"share"`
}

// Create makes a device's keys.
func Create(access Access) (*Pair, error) {
	signing, err := CreateSigning(access)
	if err != nil {
		return nil, err
	}
	share, err := CreateExchange(access)
	if err != nil {
		return nil, err
	}
	return &Pair{Sign: *signing, Share: *share}, nil
}

// CreateSigning makes only a key that signs.
func CreateSigning(access Access) (*Key, error) {
	made, err := ask(request{Op: "create-signing", Access: access})
	if err != nil {
		return nil, err
	}
	return &Key{Blob: made.Key, Public: made.PublicKey, Fingers: made.Fingers}, nil
}

// CreateExchange makes only a key that opens what is sealed.
func CreateExchange(access Access) (*Key, error) {
	made, err := ask(request{Op: "create-agreement", Access: access})
	if err != nil {
		return nil, err
	}
	return &Key{Blob: made.Key, Public: made.PublicKey, Fingers: made.Fingers}, nil
}

// Signer signs with a key of create-signing.
type Signer struct{ Key }

// NewSigner checks the key's public half.
func NewSigner(key Key) (*Signer, error) {
	_, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), key.Public)
	return &Signer{key}, err
}

func (s *Signer) Public() crypto.PublicKey {
	// NewSigner has checked it.
	key, _ := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), s.Key.Public)
	return key
}

func (s *Signer) Sign(_ io.Reader, digest []byte, options crypto.SignerOpts) ([]byte, error) {
	if options.HashFunc() != crypto.SHA256 {
		return nil, errors.New("the Secure Enclave signs SHA-256 digests")
	}
	answer, err := s.ask(request{Op: "sign", Digest: digest})
	if err != nil {
		return nil, err
	}
	return answer.Signature, nil
}

// Exchanger opens shares with a key of create-agreement.
type Exchanger struct {
	Key
	public *ecdh.PublicKey
}

// NewExchanger checks the key's public half.
func NewExchanger(key Key) (*Exchanger, error) {
	public, err := ecdh.P256().NewPublicKey(key.Public)
	return &Exchanger{Key: key, public: public}, err
}

func (e *Exchanger) PublicKey() *ecdh.PublicKey { return e.public }
func (e *Exchanger) Curve() ecdh.Curve          { return ecdh.P256() }

func (e *Exchanger) ECDH(remote *ecdh.PublicKey) ([]byte, error) {
	answer, err := e.ask(request{Op: "agree", Peer: remote.Bytes()})
	if err != nil {
		return nil, err
	}
	return answer.Secret, nil
}
