// Package keychain keeps the keys of a person in the keychain of their computer: that
// of macOS, or the Secret Service of a Linux desktop. Any program that runs as them can
// read a key there.
package keychain

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"

	"github.com/zalando/go-keyring"
)

const service = "telltale vault"

// ErrMissing is for an item that is not there.
var ErrMissing = keyring.ErrNotFound

// Store has texts by the name of their item.
type Store interface {
	Get(item string) (string, error)
	Set(item, text string) error
}

// Items is the computer's keychain. Tests have another, since that one is of a person.
var Items Store = computer{}

type computer struct{}

func (computer) Get(item string) (string, error) { return keyring.Get(service, item) }
func (computer) Set(item, text string) error     { return keyring.Set(service, item, text) }

// Pair are a device's two keys. Share is missing for who opens no shares.
type Pair struct {
	Sign, Share *ecdsa.PrivateKey
}

type stored struct {
	Sign  []byte `json:"sign"`
	Share []byte `json:"share,omitempty"`
}

// Check finds what would keep this computer from having a key.
func Check() error {
	if _, err := Items.Get("whether there is a keychain"); err != nil && !errors.Is(err, ErrMissing) {
		return unusable(err)
	}
	return nil
}

func unusable(err error) error {
	if runtime.GOOS == "darwin" {
		return fmt.Errorf("the macOS keychain can't be used: %w. Unlock it in Keychain Access, or log in at this Mac and not over SSH", err)
	}
	return fmt.Errorf("this computer has no keychain that telltale can use: %w. Install and unlock one with the Secret Service, such as GNOME Keyring, KWallet or KeePassXC", err)
}

// Save keeps keys in a new item, and never writes over another.
func Save(item string, pair Pair) error {
	if item == "" {
		return errors.New("a key in the keychain needs the name of its item")
	}
	switch _, err := Items.Get(item); {
	case err == nil:
		return fmt.Errorf("the keychain has keys for %s already", item)
	case !errors.Is(err, ErrMissing):
		return unusable(err)
	}
	var keep stored
	var err error
	if keep.Sign, err = x509.MarshalPKCS8PrivateKey(pair.Sign); err != nil {
		return err
	}
	if pair.Share != nil {
		if keep.Share, err = x509.MarshalPKCS8PrivateKey(pair.Share); err != nil {
			return err
		}
	}
	text, err := json.Marshal(keep)
	if err != nil {
		return err
	}
	if err := Items.Set(item, string(text)); err != nil {
		return unusable(err)
	}
	return nil
}

// Load reads what Save kept.
func Load(item string) (*Pair, error) {
	text, err := Items.Get(item)
	if errors.Is(err, ErrMissing) {
		return nil, fmt.Errorf("the keychain of this computer has no keys for %s: %w", item, err)
	}
	if err != nil {
		return nil, unusable(err)
	}
	var kept stored
	if err := json.Unmarshal([]byte(text), &kept); err != nil {
		// The error could quote the key.
		return nil, fmt.Errorf("the keychain's item for %s was not made by telltale", item)
	}
	pair := &Pair{}
	if pair.Sign, err = read(kept.Sign); err == nil && kept.Share != nil {
		pair.Share, err = read(kept.Share)
	}
	if err != nil {
		return nil, fmt.Errorf("the keychain's keys for %s: %w", item, err)
	}
	return pair, nil
}

func read(der []byte) (*ecdsa.PrivateKey, error) {
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("a %T is not a P-256 key", parsed)
	}
	return key, nil
}
