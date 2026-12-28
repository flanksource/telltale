package sign

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"fmt"

	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Batch signs a list of digests, so that one approval is enough for a release of
// several files. It has no settings.
type Batch struct{}

func (*Batch) Validate() error            { return nil }
func (*Batch) Kind() policy.OperationKind { return policy.SignBatch }

// Signatures is the result, in the order of the list.
type Signatures struct {
	Signatures []Named `json:"signatures"`
	PublicKey  []byte  `json:"publicKey"`
}

// Named is the signature of one digest of the list.
type Named struct {
	Name      string `json:"name"`
	SHA256    string `json:"sha256"`
	Signature []byte `json:"signature"`
}

// Do signs the input digests, which is what shasum -a 256 prints. It signs all of them
// or gives nothing.
func (*Batch) Do(ctx context.Context, use operation.Use) (any, error) {
	list, err := use.Text("digests")
	if err != nil {
		return nil, err
	}
	digests, err := policy.ParseDigests(list)
	if err != nil {
		return nil, fmt.Errorf("digests: %w", err)
	}
	key, err := use.PrivateKey()
	if err != nil {
		return nil, err
	}
	public, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return nil, err
	}
	signed := &Signatures{PublicKey: public}
	for _, d := range digests {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		signature, err := key.Sign(rand.Reader, d.SHA256[:], crypto.SHA256)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", d.Name, err)
		}
		signed.Signatures = append(signed.Signatures, Named{Name: d.Name, SHA256: hex.EncodeToString(d.SHA256[:]), Signature: signature})
	}
	return signed, nil
}
