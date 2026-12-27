// Package callers reads who may call a gateway from its settings: the people that
// SIGN_IN lets in, and the workloads whose tokens ISSUERS sign.
package callers

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/signin"
)

// Environment is where a gateway runs: a Worker, or a server of its own.
type Environment struct {
	// Setting is one by its name, or nothing.
	Setting func(name string) string
	// Secret reads one by its name, and Has reports whether there is one. Value is
	// what a setting says, or what it refers to.
	Secret func(name string) (string, error)
	Has    func(name string) bool
	Value  func(raw string) (string, error)
	// Database is where sign-ins and grants are.
	Database func() (driver.Connector, error)
	// Documents reads what issuers publish, and may keep it for a while. Outside
	// reaches everything else, and must keep nothing and follow no redirect.
	Documents, Outside http.RoundTripper
	// Log prints an entry, which holds no secret.
	Log func(entry any)
}

// signIn is SIGN_IN: the gateway's own address, and who people sign in with.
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

// People are the options of the sign-in server that SIGN_IN and the database give, or nil
// without SIGN_IN. What it is for is left to the gateway.
func (e *Environment) People() (*signin.Options, error) {
	raw := e.Setting("SIGN_IN")
	if raw == "" {
		return nil, nil
	}
	var set signIn
	if err := json.Unmarshal([]byte(raw), &set, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("SIGN_IN: %w", err)
	}
	connector, err := e.Database()
	if err != nil {
		return nil, fmt.Errorf("the database: %w", err)
	}
	return &signin.Options{
		Address: set.Address, Database: sql.OpenDB(storage{connector}), Log: func(entry signin.Entry) { e.Log(entry) },
		Provider: signin.Provider{
			Name: set.Provider.Name, Issuer: set.Provider.Issuer, Require: set.Provider.Require,
			Client: func(context.Context) (string, string, error) {
				id, err := e.Value(set.Provider.ClientID)
				if err != nil {
					return "", "", err
				}
				secret, err := e.Secret(set.Provider.Secret)
				return id, strings.TrimSpace(secret), err
			},
			Documents: e.Documents, Transport: e.Outside,
		},
	}, nil
}

// Groups are the options' groups that GOOGLE_GROUPS says how to look up, or nil
// without it. assertion signs in the name of the gateway.
func (e *Environment) Groups(assertion func(ctx context.Context, audience string) (string, error)) (func(context.Context, *identity.Caller) ([]string, error), error) {
	raw := e.Setting("GOOGLE_GROUPS")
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
	groups := signin.GoogleGroups{Account: set.Account, Provider: set.Provider, Assertion: assertion, Transport: e.Outside}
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
func (e *Environment) Issuers() ([]identity.Config, error) {
	raw := e.Setting("ISSUERS")
	if raw == "" {
		if e.Setting("SIGN_IN") == "" {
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
func (e *Environment) Workload(issuers []identity.Config, raw string) (*identity.Caller, error) {
	registry, err := identity.NewRegistry(identity.Claimed(issuers, raw), e.Documents)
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
