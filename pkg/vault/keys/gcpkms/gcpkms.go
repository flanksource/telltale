// Package gcpkms has a key in Google Cloud KMS.
package gcpkms

import (
	"context"
	"crypto"
	"fmt"
	"strings"

	"github.com/flanksource/commons-db/cloud/gcp"
	"github.com/flanksource/commons-db/connection"
	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/keys/internal/cloud"
)

// Place is set up as commons-db's connection is. Without credentials it uses those of
// the machine or job.
type Place struct {
	connection.GCPKMS `json:",inline"`
}

func (p *Place) Validate() error { return cloud.Validate(p.KeyID) }

// Client looks up the credentials, and talks to KMS.
func (p *Place) Client(ctx context.Context) (*gcp.KMSClient, error) {
	db := dbcontext.NewContext(ctx)
	if err := p.Populate(db); err != nil {
		return nil, fmt.Errorf("key %s: %w", p.KeyID, err)
	}
	options := gcp.Options{Endpoint: p.Endpoint, SkipTLSVerify: p.SkipTLSVerify}
	var err error
	switch {
	case p.Credentials != nil && p.Credentials.ValueStatic != "":
		options.TokenSource, err = gcp.CredentialsTokenSource(ctx, []byte(p.Credentials.ValueStatic), gcp.ScopeKMS)
	case p.Endpoint == "":
		// An endpoint of one's own is an emulator, which gets no token of this machine.
		options.TokenSource, err = gcp.DefaultTokenSource(ctx, gcp.ScopeKMS)
	}
	if err != nil {
		return nil, fmt.Errorf("key %s: %w", p.KeyID, err)
	}
	return gcp.NewKMSClient(options)
}

func (p *Place) Open(ctx context.Context, _ string) (keeper.Keeper, error) {
	kms, err := p.Client(ctx)
	if err != nil {
		return nil, err
	}
	return &stored{kms, p.KeyID}, nil
}

// stored encrypts and decrypts with a key.
type stored struct {
	kms   *gcp.KMSClient
	keyID string
}

func (s *stored) Encrypt(ctx context.Context, plaintext []byte) ([]byte, error) {
	sealed, err := s.kms.Encrypt(ctx, s.keyID, plaintext)
	if err != nil {
		return nil, fmt.Errorf("encrypt with key %s: %w", s.keyID, err)
	}
	return sealed, nil
}

func (s *stored) Decrypt(ctx context.Context, sealed []byte) ([]byte, error) {
	plaintext, err := s.kms.Decrypt(ctx, s.keyID, sealed)
	if err != nil {
		return nil, fmt.Errorf("decrypt with key %s: %w", s.keyID, err)
	}
	return plaintext, nil
}

func (s *stored) Close() error { return nil }

// Signer signs with one version of the key, which has to be one for that.
func (p *Place) Signer(ctx context.Context) (crypto.Signer, error) {
	if !strings.Contains(p.KeyID, "/cryptoKeyVersions/") {
		return nil, fmt.Errorf("key %s needs its version to sign, such as %s/cryptoKeyVersions/1", p.KeyID, p.KeyID)
	}
	kms, err := p.Client(ctx)
	if err != nil {
		return nil, err
	}
	text, err := kms.GetPublicKey(ctx, p.KeyID)
	if err != nil {
		return nil, fmt.Errorf("read the public half of key %s: %w", p.KeyID, err)
	}
	der, err := cloud.FromPEM(text)
	if err != nil {
		return nil, fmt.Errorf("key %s: %w", p.KeyID, err)
	}
	return cloud.NewSigner(p.KeyID, der, func(ctx context.Context, digest []byte) ([]byte, error) {
		return kms.Sign(ctx, p.KeyID, digest)
	})
}
