package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/operation/oauth"
)

const (
	secretName = "gmail/codes"
	rules      = `@id("local") permit (principal, action in [Action::"put", Action::"activate", Action::"issue"], resource == Secret::"gmail/codes");`
)

// me is whoever runs this program. A real hub learns that from its tailnet or broker.
var me = &identity.Caller{Provider: "local", Subject: "me", Claims: jwt.MapClaims{"groups": []any{}}}

// hub is the service of an offline hub, without a network.
type hub struct{ *secrets.Service }

// openHub keeps its key in a file beside the secrets, so whoever reads the directory
// has the login. That is for a test inbox alone.
func openHub(ctx context.Context, directory string) (*hub, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}
	at := func(name string) string { return filepath.Join(directory, name) }
	if _, err := os.Stat(at("key")); errors.Is(err, fs.ErrNotExist) {
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		if err := os.WriteFile(at("key"), []byte(base64.URLEncoding.EncodeToString(key)), 0o600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if err := os.WriteFile(at("rules.cedar"), []byte(rules), 0o600); err != nil {
		return nil, err
	}
	place, err := json.Marshal(map[string]any{"insecure": map[string]string{"file": at("key")}})
	if err != nil {
		return nil, err
	}
	service, err := (&secrets.Settings{
		File: at("secrets"), Key: place, Rules: at("rules.cedar"), Log: at("log"),
		Operations: map[string]map[string]json.RawMessage{secretName: {"oauth": json.RawMessage(`{}`)}},
	}).Open(ctx)
	if err != nil {
		return nil, err
	}
	return &hub{service}, nil
}

// keep makes login the one that is used.
func (h *hub) keep(ctx context.Context, login *oauth.Login) error {
	value, err := json.Marshal(login)
	if err != nil {
		return err
	}
	defer clear(value)
	put, err := h.Do(ctx, me, secrets.Put, secrets.Ask{Name: secretName, Value: value})
	if err != nil {
		return err
	}
	// The first version is active at once.
	if version := put.(*secrets.Changed).Version; version > 1 {
		_, err = h.Do(ctx, me, secrets.Activate, secrets.Ask{Name: secretName, Version: version})
	}
	return err
}

func (h *hub) issue(ctx context.Context) (*operation.Token, error) {
	given, err := h.Do(ctx, me, secrets.Issue, secrets.Ask{Name: secretName})
	if err != nil {
		return nil, err
	}
	return given.(*operation.Token), nil
}
