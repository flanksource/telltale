package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/keys"
	"github.com/flanksource/telltale/pkg/vault/keys/places"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// sealedMark begins a file that a key encrypted, so that nobody takes one for the other.
const sealedMark = "telltale-sealed-v1:"

// Storage says which key encrypts what a service keeps, as the hub's settings do:
// {awsKMS: {keyID: …}}, {gcpKMS: {keyID: …}} or {azureKeyVault: {keyID: …}}.
type Storage json.RawMessage

func (s Storage) MarshalJSON() ([]byte, error) { return json.RawMessage(s).MarshalJSON() }

func (s *Storage) UnmarshalJSON(data []byte) error {
	if _, err := places.All.Read(data); err != nil {
		return err
	}
	*s = Storage(bytes.Clone(data))
	return nil
}

// Open gives the key for a purpose, once it was tried, or nil if there is none.
func (s Storage) Open(ctx context.Context, purpose string) (keeper.Keeper, error) {
	if len(s) == 0 {
		return nil, nil
	}
	place, err := places.All.Read(s)
	if err != nil {
		return nil, err
	}
	return keys.Open(ctx, place, purpose)
}

// permitted refuses a production network whose secrets whoever reads a file could use.
func (s Storage) permitted(environment ledger.Environment, what, setting string) error {
	if environment != ledger.Production {
		return nil
	}
	var named map[string]json.RawMessage
	if len(s) > 0 {
		if err := json.Unmarshal(s, &named); err != nil {
			return err
		}
	}
	if len(named) == 0 || named["insecure"] != nil {
		return fmt.Errorf("a production network needs %s encrypted: make a key with telltale vault keys --in aws-kms --for storage, or in gcp-kms, and name it as %s", what, setting)
	}
	return nil
}

// SeedPurpose is what a ledger's seed is encrypted for.
const SeedPurpose = "ledger seed"

// Seal encrypts a secret for a file.
func Seal(ctx context.Context, key keeper.Keeper, secret []byte) ([]byte, error) {
	sealed, err := key.Encrypt(ctx, secret)
	if err != nil {
		return nil, err
	}
	return []byte(sealedMark + base64.StdEncoding.EncodeToString(sealed) + "\n"), nil
}

// readStored reads a secret from a file, which is encrypted if there is a key.
func readStored(ctx context.Context, path string, key keeper.Keeper, setting string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	text, isSealed := bytes.CutPrefix(bytes.TrimSpace(data), []byte(sealedMark))
	switch {
	case isSealed && key == nil:
		return nil, fmt.Errorf("%s is encrypted, and %s does not say with which key", path, setting)
	case !isSealed && key != nil:
		return nil, fmt.Errorf("%s is not encrypted, though %s names a key: encrypt it with telltale vault seal", path, setting)
	case !isSealed:
		return data, nil
	}
	sealed, err := base64.StdEncoding.DecodeString(string(text))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	secret, err := key.Decrypt(ctx, sealed)
	if err != nil {
		return nil, fmt.Errorf("decrypt %s: %w", path, err)
	}
	return secret, nil
}

// IsSealed says whether a file has what Seal made.
func IsSealed(data []byte) bool { return bytes.HasPrefix(bytes.TrimSpace(data), []byte(sealedMark)) }

// closed closes a key after its use, if there is one.
func closed(key keeper.Keeper, err error) error {
	if key == nil {
		return err
	}
	return errors.Join(err, key.Close())
}
