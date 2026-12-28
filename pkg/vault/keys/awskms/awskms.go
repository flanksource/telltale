// Package awskms has a key in AWS KMS.
package awskms

import (
	"context"
	"crypto"
	"encoding/json"
	"fmt"
	"maps"

	"github.com/flanksource/commons-db/cloud/aws"
	"github.com/flanksource/commons-db/connection"
	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/keys/internal/cloud"
)

// Place is set up as commons-db's connection is. Without credentials it uses those of
// the machine or job.
type Place struct {
	connection.AWSKMS `json:",inline"`
}

// MarshalJSON leaves out the credentials that are not there, which the connection writes
// as empty.
func (p Place) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(p.AWSKMS)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	maps.DeleteFunc(fields, func(_ string, value json.RawMessage) bool { return string(value) == "{}" })
	return json.Marshal(fields)
}

func (p *Place) Validate() error { return cloud.Validate(p.KeyID) }

func (p *Place) Open(ctx context.Context, _ string) (keeper.Keeper, error) {
	return cloud.Open(ctx, p.KeyID, &p.AWSKMS)
}

// Client looks up the credentials, and talks to KMS.
func (p *Place) Client(ctx context.Context) (*aws.KMS, error) {
	db := dbcontext.NewContext(ctx)
	if err := p.Populate(db); err != nil {
		return nil, fmt.Errorf("key %s: %w", p.KeyID, err)
	}
	session, err := p.AWSKMS.Client(db)
	if err != nil {
		return nil, fmt.Errorf("key %s: %w", p.KeyID, err)
	}
	return session.KMS(), nil
}

// Signer signs with the key, which has to be one for that.
func (p *Place) Signer(ctx context.Context) (crypto.Signer, error) {
	kms, err := p.Client(ctx)
	if err != nil {
		return nil, err
	}
	der, err := kms.GetPublicKey(ctx, p.KeyID)
	if err != nil {
		return nil, fmt.Errorf("read the public half of key %s: %w", p.KeyID, err)
	}
	return cloud.NewSigner(p.KeyID, der, func(ctx context.Context, digest []byte) ([]byte, error) {
		return kms.Sign(ctx, aws.KMSSignInput{KeyID: p.KeyID, Digest: digest, Algorithm: aws.KMSSignES256})
	})
}
