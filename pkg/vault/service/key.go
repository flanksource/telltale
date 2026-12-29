package service

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/keychain"
	"github.com/flanksource/telltale/pkg/vault/keys/awskms"
	"github.com/flanksource/telltale/pkg/vault/keys/gcpkms"
)

// Key says in which one place the keys of somebody or something are.
type Key struct {
	Enclave  *EnclaveKey  `json:"enclave,omitempty"`
	Keychain *KeychainKey `json:"keychain,omitempty"`
	// AWSKMS and GCPKMS are for services and jobs, which sign there. They have no key that
	// opens shares.
	AWSKMS   *awskms.Place `json:"awsKMS,omitempty"`
	GCPKMS   *gcpkms.Place `json:"gcpKMS,omitempty"`
	Insecure *InsecureKey  `json:"insecure,omitempty"`
}

// EnclaveKey is a file that only this Mac's Secure Enclave can use.
type EnclaveKey struct {
	File string `json:"file"`
}

// KeychainKey is an item in the keychain of a person's computer.
type KeychainKey struct {
	Item string `json:"item"`
}

// InsecureKey are plain files in PEM, which whoever reads them can use anywhere.
type InsecureKey struct {
	// File signs.
	File string `json:"file"`
	// Share opens shares, for a device.
	Share string `json:"share,omitempty"`
}

// Keys are what somebody uses. Share is nil for who opens no shares.
type Keys struct {
	Sign  crypto.Signer
	Share ecdh.KeyExchanger
	// ReadHourly is there if Sign is not for each read of a ledger.
	ReadHourly *vault.ReadHourly
}

// Point is the public half that signatures are checked with.
func (k *Keys) Point() ([]byte, error) { return vault.Point(k.Sign.Public()) }

const howToKey = "telltale vault keys makes keys and prints this setting. For keys that are in files, telltale vault keys --in keychain --from <directory> moves them"

func (k *Key) UnmarshalJSON(data []byte) error {
	if data = bytes.TrimSpace(data); len(data) > 0 && data[0] == '"' {
		return fmt.Errorf("key has a place now, such as {keychain: {item: …}}, and not a file: %s", howToKey)
	}
	type plain Key
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode((*plain)(k)); err != nil {
		return fmt.Errorf("key: %w", err)
	}
	return k.Validate()
}

// Validate finds a key that is in no place, or in several.
func (k *Key) Validate() error {
	places := 0
	for _, place := range []struct {
		there bool
		value string
		needs string
	}{
		{k.Enclave != nil, k.enclaveFile(), "key.enclave needs its file"},
		{k.Keychain != nil, k.item(), "key.keychain needs its item"},
		{k.AWSKMS != nil, k.cloudKey(), "key.awsKMS needs its keyID"},
		{k.GCPKMS != nil, k.cloudKey(), "key.gcpKMS needs its keyID"},
		{k.Insecure != nil, k.plainFile(), "key.insecure needs its file"},
	} {
		if !place.there {
			continue
		}
		if places++; place.value == "" {
			return errors.New(place.needs)
		}
	}
	if places != 1 {
		return fmt.Errorf("key has to say one place, and says %d: %s", places, howToKey)
	}
	return nil
}

func (k *Key) enclaveFile() string {
	if k.Enclave == nil {
		return ""
	}
	return k.Enclave.File
}

func (k *Key) item() string {
	if k.Keychain == nil {
		return ""
	}
	return k.Keychain.Item
}

func (k *Key) cloudKey() string {
	switch {
	case k.AWSKMS != nil:
		return k.AWSKMS.KeyID
	case k.GCPKMS != nil:
		return k.GCPKMS.KeyID
	}
	return ""
}

func (k *Key) plainFile() string {
	if k.Insecure == nil {
		return ""
	}
	return k.Insecure.File
}

// IsZero is for settings that do not say where a key is.
func (k Key) IsZero() bool { return k == Key{} }

// Open gives the keys. Reason is what a Mac shows when it asks for a finger.
func (k *Key) Open(ctx context.Context, reason string) (*Keys, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	switch {
	case k.Enclave != nil:
		return openEnclave(k.Enclave.File, reason)
	case k.Keychain != nil:
		pair, err := keychain.Load(k.Keychain.Item)
		if err != nil {
			return nil, err
		}
		keys := &Keys{Sign: pair.Sign}
		if pair.Share != nil {
			keys.Share, err = pair.Share.ECDH()
		}
		return keys, err
	case k.AWSKMS != nil:
		signer, err := k.AWSKMS.Signer(ctx)
		return &Keys{Sign: signer, ReadHourly: &vault.ReadHourly{}}, err
	case k.GCPKMS != nil:
		signer, err := k.GCPKMS.Signer(ctx)
		return &Keys{Sign: signer, ReadHourly: &vault.ReadHourly{}}, err
	}
	sign, err := ReadKey(k.Insecure.File)
	if err != nil || k.Insecure.Share == "" {
		return &Keys{Sign: sign}, err
	}
	private, err := ReadKey(k.Insecure.Share)
	if err != nil {
		return nil, err
	}
	share, err := private.ECDH()
	return &Keys{Sign: sign, Share: share}, err
}

func openEnclave(path, reason string) (*Keys, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var pair enclave.Pair
	if err := json.Unmarshal(data, &pair); err != nil {
		return nil, fmt.Errorf("%s has no keys of a Secure Enclave: %w", path, err)
	}
	// Whoever opens the keys does one thing with them, which can need both.
	touch := &enclave.Touch{}
	pair.Sign.Reason, pair.Share.Reason, pair.Sign.Touch, pair.Share.Touch = reason, reason, touch, touch
	signer, err := enclave.NewSigner(pair.Sign)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	share, err := enclave.NewExchanger(pair.Share)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	reads := pair.Sign
	reads.Reason, reads.Touch = "read your vault for an hour", &enclave.Touch{}
	return &Keys{Sign: signer, Share: share, ReadHourly: &vault.ReadHourly{Key: &enclave.Signer{Key: reads}}}, nil
}

// moved is a setting that key has now.
type moved struct{}

func (*moved) UnmarshalJSON([]byte) error {
	return fmt.Errorf("enclave and share are a part of key now, such as key: {enclave: {file: …}}: %s", howToKey)
}
