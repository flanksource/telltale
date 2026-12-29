package service

import (
	"crypto"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/enclave"
)

// readingKey keeps the reading hour of a person, so that the next command needs no
// finger. The key is in the Secure Enclave, and works while the Mac is unlocked.
type readingKey struct {
	path  string
	made  *enclave.Key
	touch enclave.Touch
}

type keptReading struct {
	Key     enclave.Key    `json:"key"`
	Reading *vault.Reading `json:"reading"`
}

func (i Identity) readingPath() string { return filepath.Join(i.Directory, "reading.json") }

func (r *readingKey) New() (_ crypto.Signer, err error) {
	if r.made, err = enclave.CreateSigning(enclave.Unlocked); err != nil {
		return nil, err
	}
	return r.signer(*r.made)
}

func (r *readingKey) signer(key enclave.Key) (crypto.Signer, error) {
	key.Touch = &r.touch
	return enclave.NewSigner(key)
}

func (r *readingKey) Load() (crypto.Signer, *vault.Reading, error) {
	data, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var kept keptReading
	if err := json.Unmarshal(data, &kept); err != nil {
		return nil, nil, fmt.Errorf("%s: %w: remove it with telltale vault lock", r.path, err)
	}
	signer, err := r.signer(kept.Key)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w: remove it with telltale vault lock", r.path, err)
	}
	return signer, kept.Reading, nil
}

func (r *readingKey) Save(reading *vault.Reading) error {
	data, err := json.Marshal(keptReading{*r.made, reading})
	if err != nil {
		return err
	}
	return Replace(r.path, data)
}

// Lock ends a reading hour that is kept, and says whether there was one.
func (i Identity) Lock() (bool, error) {
	err := os.Remove(i.readingPath())
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}
