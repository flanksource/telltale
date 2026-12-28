// Package keychaintest stands in for the keychain of a computer, so that no test
// changes that of whoever runs it.
package keychaintest

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	"github.com/flanksource/telltale/pkg/vault/keychain"
)

// Folder has each item in a file, which several processes can share.
type Folder string

func (f Folder) path(item string) string {
	return filepath.Join(string(f), hex.EncodeToString([]byte(item)))
}

func (f Folder) Get(item string) (string, error) {
	data, err := os.ReadFile(f.path(item))
	if errors.Is(err, os.ErrNotExist) {
		err = keychain.ErrMissing
	}
	return string(data), err
}

func (f Folder) Set(item, text string) error {
	if err := os.MkdirAll(string(f), 0o700); err != nil {
		return err
	}
	return os.WriteFile(f.path(item), []byte(text), 0o600)
}

// Broken is a computer without a keychain.
type Broken struct{ Err error }

func (b Broken) Get(string) (string, error) { return "", b.Err }
func (b Broken) Set(string, string) error   { return b.Err }
