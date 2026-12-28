// Package sign signs a digest with a private key.
package sign

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"

	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Operation has no settings.
type Operation struct{}

func (*Operation) Validate() error            { return nil }
func (*Operation) Kind() policy.OperationKind { return policy.Sign }

// Signature is the result.
type Signature struct {
	Signature []byte `json:"signature"`
	PublicKey []byte `json:"publicKey"`
}

// Do signs the input sha256.
func (*Operation) Do(_ context.Context, use operation.Use) (any, error) {
	encoded, err := use.Text("sha256")
	if err != nil {
		return nil, err
	}
	digest, err := hex.DecodeString(encoded)
	if err != nil || len(digest) != sha256.Size {
		return nil, errors.New("sha256 is not a digest in hexadecimal")
	}
	key, err := use.PrivateKey()
	if err != nil {
		return nil, err
	}
	signature, err := key.Sign(rand.Reader, digest, crypto.SHA256)
	if err != nil {
		return nil, err
	}
	public, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return nil, err
	}
	return &Signature{Signature: signature, PublicKey: public}, nil
}
