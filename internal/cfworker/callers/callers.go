//go:build js && wasm

// Package callers reads who may call a Worker from its bindings: the people that
// SIGN_IN lets in, and the workloads whose tokens ISSUERS sign.
package callers

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/syumai/workers-go/cloudflare"
	"github.com/syumai/workers-go/cloudflare/d1"

	"github.com/flanksource/telltale/internal/cfworker"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/signin"
)

// signIn is SIGN_IN: the Worker's own address, and who people sign in with.
type signIn struct {
	Address  string `json:"address"`
	Provider struct {
		Name     string            `json:"name"`
		Issuer   string            `json:"issuer"`
		ClientID string            `json:"client_id"`
		Secret   string            `json:"secret"`
		Require  map[string]string `json:"require"`
	} `json:"provider"`
}

// People are the options of the sign-in server that SIGN_IN and DB give, or nil
// without SIGN_IN. What it is for is left to the Worker.
func People() (*signin.Options, error) {
	raw := cloudflare.Getenv("SIGN_IN")
	if raw == "" {
		return nil, nil
	}
	var set signIn
	if err := json.Unmarshal([]byte(raw), &set, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("SIGN_IN: %w", err)
	}
	connector, err := d1.OpenConnector("DB")
	if err != nil {
		return nil, fmt.Errorf("DB: %w", err)
	}
	return &signin.Options{
		Address: set.Address, Database: sql.OpenDB(storage{connector}), Log: cfworker.Log[signin.Entry],
		Provider: signin.Provider{
			Name: set.Provider.Name, Issuer: set.Provider.Issuer, Require: set.Provider.Require,
			Client: func(context.Context) (string, string, error) {
				id, err := cfworker.Value(set.Provider.ClientID)
				if err != nil {
					return "", "", err
				}
				secret, err := cfworker.Secret(set.Provider.Secret)
				return id, strings.TrimSpace(secret), err
			},
			Documents: cfworker.Keys{}, Transport: cfworker.Outside{},
		},
	}, nil
}

// Groups are the options' groups that GOOGLE_GROUPS says how to look up, or nil
// without it. assertion signs in the name of the Worker.
func Groups(assertion func(ctx context.Context, audience string) (string, error)) (func(context.Context, *identity.Caller) ([]string, error), error) {
	raw := cloudflare.Getenv("GOOGLE_GROUPS")
	if raw == "" {
		return nil, nil
	}
	var set struct {
		Account  string `json:"account"`
		Provider string `json:"provider"`
	}
	if err := json.Unmarshal([]byte(raw), &set, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("GOOGLE_GROUPS: %w", err)
	}
	groups := signin.GoogleGroups{Account: set.Account, Provider: set.Provider, Assertion: assertion, Transport: cfworker.Outside{}}
	if err := groups.Validate(); err != nil {
		return nil, fmt.Errorf("GOOGLE_GROUPS: %w", err)
	}
	return func(ctx context.Context, caller *identity.Caller) ([]string, error) {
		names, err := groups.Of(ctx, caller)
		return names, away(err)
	}, nil
}

// Issuers are ISSUERS, who sign the tokens of workloads. There may be none
// where people sign in.
func Issuers() ([]identity.Config, error) {
	raw := cloudflare.Getenv("ISSUERS")
	if raw == "" {
		if cloudflare.Getenv("SIGN_IN") == "" {
			return nil, errors.New("set ISSUERS, SIGN_IN or both")
		}
		return nil, nil
	}
	var listed []identity.Config
	if err := json.Unmarshal([]byte(raw), &listed, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("ISSUERS: %w", err)
	}
	if err := errors.Join(identity.ValidateConfigs(listed), named(listed)); err != nil {
		return nil, fmt.Errorf("ISSUERS: %w", err)
	}
	return listed, nil
}

// Workload is whose token one of the issuers signed. That the issuer's keys cannot
// be read is an ErrOutage.
func Workload(issuers []identity.Config, raw string) (*identity.Caller, error) {
	registry, err := identity.NewRegistry(identity.Claimed(issuers, raw), cfworker.Keys{})
	if err != nil {
		return nil, away(err)
	}
	return registry.Verify(raw)
}

// named refuses an issuer without a name: policies tell callers apart by it.
func named(issuers []identity.Config) error {
	if len(issuers) == 0 {
		return errors.New("there are none")
	}
	for _, issuer := range issuers {
		if issuer.Name == "" {
			return fmt.Errorf("%s has no name", issuer.Issuer)
		}
	}
	return nil
}
