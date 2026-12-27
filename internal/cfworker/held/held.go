//go:build js && wasm

// Package held reads CREDENTIALS: what a gateway sends requests with, and whoever
// asks it never sees.
package held

import (
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/syumai/workers-go/cloudflare"

	"github.com/flanksource/telltale/internal/cfworker"
	"github.com/flanksource/telltale/pkg/proxy/mcp"
)

// Credential is one of CREDENTIALS, by the name policies know it by: the only
// origin it may go to, the binding that holds it, and the header it travels in
// when not as a bearer token.
type Credential struct {
	Origin string `json:"origin"`
	Secret string `json:"secret"`
	Header string `json:"header"`
}

// Credentials are all of them. There may be none.
func Credentials() (map[string]Credential, error) {
	raw := cloudflare.Getenv("CREDENTIALS")
	if raw == "" {
		return nil, nil
	}
	var listed map[string]Credential
	if err := json.Unmarshal([]byte(raw), &listed, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("CREDENTIALS: %w", err)
	}
	return listed, nil
}

// Read is the credential as a request carries it.
func (c Credential) Read() (mcp.Header, error) {
	value, err := cfworker.Secret(c.Secret)
	if c.Header != "" {
		return mcp.Header{Origin: c.Origin, Name: c.Header, Value: value}, err
	}
	return mcp.Header{Origin: c.Origin, Name: "Authorization", Prefix: "Bearer ", Value: value}, err
}

// Ready reads every credential, and tries none.
func Ready() error {
	listed, err := Credentials()
	if err != nil {
		return err
	}
	for name, credential := range listed {
		if header, err := credential.Read(); err != nil || header.Value == "" {
			return errors.Join(fmt.Errorf("CREDENTIALS: %s is empty", name), err)
		}
	}
	return nil
}
