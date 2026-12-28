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
		return &Made{SignKey: pair.Sign.Public, ShareKey: pair.Share.Public, Files: []string{path}}, WriteNew(path, data)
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
		if err := WriteNew(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil {
			return nil, err
		}
		made.Files = append(made.Files, path)
	}
	return made, nil
}

// WriteNew writes a file that only its owner can read, and never over another.
func WriteNew(path string, data []byte) (err error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	_, err = file.Write(data)
	return err
}

// Replace puts new content in a file at once, so that nobody reads half of it.
func Replace(path string, data []byte) error {
	next := path + ".new"
	if err := os.Remove(next); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := WriteNew(next, data); err != nil {
		return err
	}
	return os.Rename(next, path)
}

// EnsureSeed reads a seed, or makes it where there is none.
func EnsureSeed(path string) ([]byte, error) {
	seed, err := ReadSeed(path)
	if !errors.Is(err, os.ErrNotExist) {
		return seed, err
	}
	seed = ledger.NewSeed()
	return seed, WriteNew(path, []byte(base64.StdEncoding.EncodeToString(seed)+"\n"))
}

// PublicKey is the public half of a signing key: of one in PEM, or of one that
// telltale-enclave made. The second answer says whether it is in an enclave.
func PublicKey(path string) (point []byte, inEnclave bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	var pair enclave.Pair
	if json.Unmarshal(data, &pair) == nil && len(pair.Sign.Public) > 0 {
		return pair.Sign.Public, true, nil
	}
	key, err := ReadKey(path)
	if err != nil {
		return nil, false, err
	}
	point, err = vault.Point(key.Public())
	return point, false, err
}
