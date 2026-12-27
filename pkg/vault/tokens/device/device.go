// Package device signs tokens with a key in the Secure Enclave of a Mac. An
// iPhone's key is a crypto.Signer too, so its app needs jwtissuer.FromKey alone.
package device

import (
	"fmt"

	"github.com/flanksource/commons-db/secret/keeper/jwtissuer"

	"github.com/flanksource/telltale/pkg/vault/enclave"
)

// Make makes a key for a file, and never writes over another.
func Make(helper enclave.Helper, path string, access enclave.Access) error {
	return enclave.Save(path, func() (*enclave.Key, error) { return enclave.CreateSigning(helper, access) })
}

// Open is a key that Make made. Reason is for whoever is asked for a finger.
func Open(path, reason string) (jwtissuer.Signer, error) {
	key, err := enclave.Load(path, reason)
	if err != nil {
		return nil, err
	}
	signer, err := enclave.NewSigner(key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return jwtissuer.FromKey(signer), nil
}
