package service

import (
	"crypto/ecdh"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/flanksource/telltale/pkg/vault/client"
)

// Requests keeps what somebody asked for, with the only key that opens each
// result, so that they can read it later.
type Requests struct{ Directory string }

type kept struct {
	Key     []byte    `json:"key"`
	Expires time.Time `json:"expires"`
}

var requestID = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (r Requests) path(id string) (string, error) {
	if !requestID.MatchString(id) {
		return "", fmt.Errorf("%q is not a request", id)
	}
	return filepath.Join(r.Directory, "requests", id+".json"), nil
}

// Keep writes one down.
func (r Requests) Keep(asked *client.Asked) error {
	path, err := r.path(asked.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	text, err := json.Marshal(kept{Key: asked.Key.Bytes(), Expires: asked.Expires})
	if err != nil {
		return err
	}
	return os.WriteFile(path, text, 0o600)
}

// Find reads one that was kept.
func (r Requests) Find(id string) (*client.Asked, error) {
	path, err := r.path(id)
	if err != nil {
		return nil, err
	}
	text, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("request %s was not made here, or its result was read already", id)
	}
	if err != nil {
		return nil, err
	}
	var found kept
	if err := json.Unmarshal(text, &found); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	key, err := ecdh.P256().NewPrivateKey(found.Key)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &client.Asked{ID: id, Key: key, Expires: found.Expires}, nil
}

// Forget removes one, after its result was read.
func (r Requests) Forget(id string) error {
	path, err := r.path(id)
	if err != nil {
		return err
	}
	return os.Remove(path)
}
