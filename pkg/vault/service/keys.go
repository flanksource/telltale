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
	"fmt"
	"os"
	"path/filepath"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/keychain"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Place is where new keys go.
type Place string

const (
	InEnclave  Place = "enclave"
	InKeychain Place = "keychain"
	// InFiles is for a pod, which has nothing else, and for tests. No person gets it.
	InFiles Place = "insecure"
)

// NewKeys makes the keys of a person or a device.
type NewKeys struct {
	In Place
	// Directory has the file of keys in the Secure Enclave. Those in the keychain have
	// its path as the name of their item.
	Directory string
	// TouchID needs a finger for each use of a key in the Secure Enclave.
	TouchID bool
	// From is a directory with sign.pem, and share.pem for a device, to move into the
	// keychain in place of new keys.
	From string
}

// Made are the public halves, for the member's enrolment, and the setting that says
// where the keys are.
type Made struct {
	SignKey  []byte `json:"signKey"`
	ShareKey []byte `json:"shareKey,omitempty"`
	Key      Key    `json:"key"`
}

// Where is the setting of the keys that Make would make.
func (n NewKeys) Where() Key {
	switch n.In {
	case InEnclave:
		return Key{Enclave: &EnclaveKey{File: filepath.Join(n.Directory, "enclave.json")}}
	case InKeychain:
		return Key{Keychain: &KeychainKey{Item: n.Directory}}
	}
	return Key{Insecure: &InsecureKey{File: filepath.Join(n.Directory, "sign.pem"), Share: filepath.Join(n.Directory, "share.pem")}}
}

// Make writes new keys, and never over others.
func (n NewKeys) Make() (*Made, error) {
	if n.From != "" && n.In != InKeychain {
		return nil, errors.New("keys that are in files can be moved only into the keychain: the Secure Enclave uses no key that was ever outside it")
	}
	made := &Made{Key: n.Where()}
	switch n.In {
	case InEnclave:
		return made, n.inEnclave(made)
	case InKeychain:
		pair, err := n.pair()
		if err != nil {
			return nil, err
		}
		if err := made.publish(pair); err != nil {
			return nil, err
		}
		return made, keychain.Save(made.Key.Keychain.Item, *pair)
	case InFiles:
		pair, err := newPair()
		if err != nil {
			return nil, err
		}
		if err := made.publish(pair); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(n.Directory, 0o700); err != nil {
			return nil, err
		}
		return made, errors.Join(writeKey(made.Key.Insecure.File, pair.Sign), writeKey(made.Key.Insecure.Share, pair.Share))
	}
	return nil, fmt.Errorf("keys can't be kept in %q: give %s or %s", n.In, InEnclave, InKeychain)
}

func (n NewKeys) inEnclave(made *Made) error {
	path := made.Key.Enclave.File
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s has keys already", path)
	}
	access := enclave.Unlocked
	if n.TouchID {
		access = enclave.Person
	}
	pair, err := enclave.Create(access)
	if err != nil {
		return err
	}
	made.SignKey, made.ShareKey = pair.Sign.Public, pair.Share.Public
	data, err := json.Marshal(pair)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(n.Directory, 0o700); err != nil {
		return err
	}
	return WriteNew(path, data)
}

// pair is new, or what files have.
func (n NewKeys) pair() (_ *keychain.Pair, err error) {
	if n.From == "" {
		return newPair()
	}
	pair := &keychain.Pair{}
	if pair.Sign, err = ReadKey(filepath.Join(n.From, "sign.pem")); err != nil {
		return nil, err
	}
	// An administrator who has no device needs none.
	if pair.Share, err = ReadKey(filepath.Join(n.From, "share.pem")); errors.Is(err, os.ErrNotExist) {
		return pair, nil
	}
	return pair, err
}

func newPair() (*keychain.Pair, error) {
	sign, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	share, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return &keychain.Pair{Sign: sign, Share: share}, err
}

func (m *Made) publish(pair *keychain.Pair) (err error) {
	if m.SignKey, err = vault.Point(pair.Sign.Public()); err == nil && pair.Share != nil {
		m.ShareKey, err = vault.Point(pair.Share.Public())
	}
	return err
}

func keyPEM(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), err
}

func writeKey(path string, key *ecdsa.PrivateKey) error {
	text, err := keyPEM(key)
	if err != nil {
		return err
	}
	return WriteNew(path, text)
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
