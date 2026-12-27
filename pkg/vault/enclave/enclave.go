// Package enclave uses P-256 keys in a Mac's Secure Enclave, through the helper
// in clients/apple.
package enclave

import (
	"bytes"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
)

// Helper is the path of telltale-enclave.
type Helper string

type request struct {
	Op        string `json:"op"`
	Key       []byte `json:"key,omitempty"`
	Digest    []byte `json:"digest,omitempty"`
	Peer      []byte `json:"peer,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Biometric *bool  `json:"biometric,omitempty"`
}

type response struct {
	Key       []byte `json:"key"`
	PublicKey []byte `json:"publicKey"`
	Signature []byte `json:"signature"`
	Secret    []byte `json:"secret"`
}

func (h Helper) ask(r request) (*response, error) {
	input, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	var stdout, stderr bytes.Buffer
	command := exec.Command(string(h))
	command.Stdin, command.Stdout, command.Stderr = bytes.NewReader(input), &stdout, &stderr
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("the Secure Enclave: %w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	var answer response
	return &answer, json.Unmarshal(stdout.Bytes(), &answer)
}

// Key is one that only this Mac's Secure Enclave can use.
type Key struct {
	Helper Helper `json:"helper"`
	// Blob is the key, encrypted by the Secure Enclave.
	Blob   []byte `json:"blob"`
	Public []byte `json:"public"`
	// Reason is shown with the request for a finger.
	Reason string `json:"-"`
}

// Pair are a device's two keys.
type Pair struct {
	Sign  Key `json:"sign"`
	Share Key `json:"share"`
}

// Create makes a device's keys. With biometric each use needs Touch ID.
func Create(helper Helper, biometric bool) (*Pair, error) {
	signing, err := helper.ask(request{Op: "create-signing", Biometric: &biometric})
	if err != nil {
		return nil, err
	}
	agreement, err := helper.ask(request{Op: "create-agreement", Biometric: &biometric})
	if err != nil {
		return nil, err
	}
	return &Pair{Sign: Key{Helper: helper, Blob: signing.Key, Public: signing.PublicKey}, Share: Key{Helper: helper, Blob: agreement.Key, Public: agreement.PublicKey}}, nil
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
	answer, err := s.Helper.ask(request{Op: "sign", Key: s.Blob, Digest: digest, Reason: s.Reason})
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
	answer, err := e.Helper.ask(request{Op: "agree", Key: e.Blob, Peer: remote.Bytes(), Reason: e.Reason})
	if err != nil {
		return nil, err
	}
	return answer.Secret, nil
}
