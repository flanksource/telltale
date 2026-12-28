package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/keys"
	"github.com/flanksource/telltale/pkg/vault/keys/device"
	"github.com/flanksource/telltale/pkg/vault/keys/places"
	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/operation/kinds"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Settings of a hub that keeps secrets.
type Settings struct {
	// File has the secrets, encrypted.
	File string `json:"file"`
	// Key is where the key is that protects them: one of keys/places.
	Key json.RawMessage `json:"key"`
	// Rules is a file with Cedar policies on who may do what.
	Rules string `json:"rules"`
	// Log is a file with every attempt. It has the names of secrets.
	Log string `json:"log"`
	// Operations are what can be done with each secret, by its name.
	Operations map[string]map[string]json.RawMessage `json:"operations,omitempty"`
	// Recovery is who can move the secrets to another machine.
	Recovery *Administrators `json:"recovery,omitempty"`
}

type checked struct {
	place      keys.Place
	operations map[string]map[policy.OperationKind]operation.Operation
}

func (s *Settings) check() (*checked, error) {
	if s.File == "" || s.Rules == "" || s.Log == "" || len(s.Key) == 0 {
		return nil, errors.New("secrets: it needs a file, a key, rules and a log")
	}
	if filepath.Clean(s.File) == filepath.Clean(s.Log) {
		return nil, errors.New("secrets: the file and the log are the same")
	}
	c := &checked{operations: map[string]map[policy.OperationKind]operation.Operation{}}
	var err error
	if c.place, err = places.All.Read(s.Key); err != nil {
		return nil, fmt.Errorf("secrets: key: %w", err)
	}
	if s.Recovery != nil {
		if err := s.Recovery.Validate(); err != nil {
			return nil, fmt.Errorf("secrets: %w", err)
		}
	} else if _, enclave := c.place.(*device.Place); enclave {
		return nil, errors.New("secrets: a key in a Secure Enclave is lost with its Mac, so it needs recovery by administrators")
	}
	for _, name := range slices.Sorted(maps.Keys(s.Operations)) {
		if !named.MatchString(name) {
			return nil, fmt.Errorf("secrets: operations: %q is no name of a secret", name)
		}
		if c.operations[name], err = kinds.All.Read(s.Operations[name]); err != nil {
			return nil, fmt.Errorf("secrets: operations: %s: %w", name, err)
		}
	}
	return c, nil
}

// Validate finds settings that cannot work, without opening anything.
func (s *Settings) Validate() error {
	_, err := s.check()
	return err
}

// OpenKey opens the key that protects the secrets.
func (s *Settings) OpenKey(ctx context.Context) (keeper.Keeper, error) {
	c, err := s.check()
	if err != nil {
		return nil, err
	}
	return keys.Open(ctx, c.place, purpose)
}

// Open starts the service.
func (s *Settings) Open(ctx context.Context) (_ *Service, err error) {
	c, err := s.check()
	if err != nil {
		return nil, err
	}
	rules, err := ReadRules(s.Rules)
	if err != nil {
		return nil, err
	}
	key, err := keys.Open(ctx, c.place, purpose)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, key.Close()) }()
	journal, err := openJournal(s.Log)
	if err != nil {
		return nil, err
	}
	store, err := OpenStore(ctx, s.File, key, s.Recovery)
	if err != nil {
		return nil, errors.Join(err, journal.Close())
	}
	return &Service{store: store, rules: rules, journal: journal, operations: c.operations, http: &http.Client{Timeout: time.Minute}, now: time.Now}, nil
}
