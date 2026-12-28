package provision

import (
	"crypto/x509"
	"encoding/pem"
	"errors"

	"github.com/flanksource/telltale/pkg/vault"
)

// pointOf is a public key in DER, as members have it.
func pointOf(der []byte) ([]byte, error) {
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	return vault.Point(key)
}

func pointOfPEM(text string) ([]byte, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, errors.New("the public key is not PEM")
	}
	return pointOf(block.Bytes)
}
