package service

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// NewKeys makes the keys of a person or a device.
type NewKeys struct {
	Directory string
	// Enclave is the path of telltale-enclave. Without it the keys are files.
	Enclave string
	TouchID bool
}

// Made are the public halves, for the member's enrolment, and where the keys
// are.
type Made struct {
	SignKey  []byte   `json:"signKey"`
	ShareKey []byte   `json:"shareKey"`
	Files    []string `json:"files"`
}

// Make writes new keys, and never over others.
func (n NewKeys) Make() (*Made, error) {
	if err := os.MkdirAll(n.Directory, 0o700); err != nil {
		return nil, err
	}
	if n.Enclave != "" {
		access := enclave.Unlocked
		if n.TouchID {
			access = enclave.Person
		}
		pair, err := enclave.Create(enclave.Helper(n.Enclave), access)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(pair)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(n.Directory, "enclave.json")
		return &Made{SignKey: pair.Sign.Public, ShareKey: pair.Share.Public, Files: []string{path}}, writeNew(path, data)
	}
	made := &Made{}
	for _, key := range []struct {
		name  string
		point *[]byte
	}{{"sign.pem", &made.SignKey}, {"share.pem", &made.ShareKey}} {
		private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		if *key.point, err = vault.Point(private.Public()); err != nil {
			return nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(private)
		if err != nil {
			return nil, err
		}
		path := filepath.Join(n.Directory, key.name)
		if err := writeNew(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil {
			return nil, err
		}
		made.Files = append(made.Files, path)
	}
	return made, nil
}

func writeNew(path string, data []byte) (err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	_, err = file.Write(data)
	return err
}

// EnsureSeed reads a seed, or makes it where there is none.
func EnsureSeed(path string) ([]byte, error) {
	seed, err := ReadSeed(path)
	if !errors.Is(err, os.ErrNotExist) {
		return seed, err
	}
	seed = ledger.NewSeed()
	return seed, writeNew(path, []byte(base64.StdEncoding.EncodeToString(seed)+"\n"))
}
