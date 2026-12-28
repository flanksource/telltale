package cloud

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"time"
)

// patience is how long one signature may take, since crypto.Signer has no context.
const patience = 30 * time.Second

// Signer signs with a P-256 key that never leaves a key service.
type Signer struct {
	KeyID  string
	public *ecdsa.PublicKey
	sign   func(ctx context.Context, digest []byte) ([]byte, error)
}

// NewSigner checks the public half of a key, which is in DER.
func NewSigner(keyID string, der []byte, sign func(ctx context.Context, digest []byte) ([]byte, error)) (*Signer, error) {
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("the public half of key %s: %w", keyID, err)
	}
	public, ok := parsed.(*ecdsa.PublicKey)
	if !ok || public.Curve != elliptic.P256() {
		return nil, fmt.Errorf("key %s can't sign for a vault, which needs one of the curve P-256 (ECC_NIST_P256 in AWS, EC_SIGN_P256_SHA256 in Google Cloud)", keyID)
	}
	return &Signer{KeyID: keyID, public: public, sign: sign}, nil
}

// FromPEM is the DER of a public key in PEM.
func FromPEM(text string) ([]byte, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, errors.New("the public key is not PEM")
	}
	return block.Bytes, nil
}

func (s *Signer) Public() crypto.PublicKey { return s.public }

func (s *Signer) Sign(_ io.Reader, digest []byte, options crypto.SignerOpts) ([]byte, error) {
	if options.HashFunc() != crypto.SHA256 {
		return nil, errors.New("a vault's key signs SHA-256 digests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	signature, err := s.sign(ctx, digest)
	if err != nil {
		return nil, fmt.Errorf("sign with key %s: %w", s.KeyID, err)
	}
	return signature, nil
}
