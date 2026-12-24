//go:build js && wasm

// Command mcp-worker is pkg/proxy/mcp as a Cloudflare Worker. The runtime
// starts it afresh for each request.
package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"

	"github.com/syumai/workers-go/cloudflare"
	"github.com/syumai/workers-go/cloudflare/fetch"

	"github.com/flanksource/telltale/internal/cfworker"
	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/mcp"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

func main() { cfworker.Serve(build, ready) }

// credential is one of CREDENTIALS, by the name policies know it by: the only
// origin it may go to, the binding that holds it, and the header it travels in
// when not as a bearer token.
type credential struct {
	Origin string `json:"origin"`
	Secret string `json:"secret"`
	Header string `json:"header"`
}

func credentials() (map[string]credential, error) {
	raw := cloudflare.Getenv("CREDENTIALS")
	if raw == "" {
		return nil, nil
	}
	var listed map[string]credential
	if err := json.Unmarshal([]byte(raw), &listed, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("CREDENTIALS: %w", err)
	}
	return listed, nil
}

func build() (http.Handler, error) {
	settings, err := cfworker.Settings("ISSUERS", "POLICY")
	if err != nil {
		return nil, err
	}
	var issuers []identity.Config
	if err := json.Unmarshal([]byte(settings["ISSUERS"]), &issuers, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("ISSUERS: %w", err)
	}
	if err := errors.Join(identity.ValidateConfigs(issuers), named(issuers)); err != nil {
		return nil, fmt.Errorf("ISSUERS: %w", err)
	}
	policies, err := cedar.Load("policy.cedar", []byte(settings["POLICY"]))
	if err != nil {
		return nil, err
	}
	listed, err := credentials()
	if err != nil {
		return nil, err
	}
	return mcp.New(mcp.Options{
		Find: find, Policies: policies, Log: cfworker.Log[mcp.Entry], Transform: cfworker.Transform,
		Transport: fetch.NewClient().HTTPClient(fetch.RedirectModeManual).Transport,
		Credential: func(_ context.Context, name string) (mcp.Header, error) {
			known, ok := listed[name]
			if !ok {
				return mcp.Header{}, errors.New("CREDENTIALS does not have it")
			}
			return known.read()
		},
		Verify: func(raw string) (*identity.Caller, error) {
			registry, err := identity.NewRegistry(identity.Claimed(issuers, raw), cfworker.Keys{})
			if err != nil {
				return nil, err
			}
			return registry.Verify(raw)
		},
	})
}

// find reads a policy from the database for each request, so that one counts
// as soon as it is written.
func find(_ context.Context, name string) (*policy.EgressPolicy, error) {
	database := cloudflare.GetBinding("DB")
	if database.IsUndefined() {
		return nil, errors.New("DB is not bound")
	}
	document, err := cfworker.Await(database.Call("prepare", "SELECT document FROM egress_policies WHERE name = ?").Call("bind", name).Call("first", "document"))
	if err != nil {
		return nil, err
	}
	if document.IsNull() {
		return nil, nil
	}
	return policy.Decode([]byte(document.String()))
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

func (c credential) read() (mcp.Header, error) {
	value, err := cfworker.Secret(c.Secret)
	if c.Header != "" {
		return mcp.Header{Origin: c.Origin, Name: c.Header, Value: value}, err
	}
	return mcp.Header{Origin: c.Origin, Name: "Authorization", Prefix: "Bearer ", Value: value}, err
}

// ready reads the database and every credential, without trying them.
func ready() error {
	listed, err := credentials()
	if err != nil {
		return err
	}
	for name, credential := range listed {
		if header, err := credential.read(); err != nil || header.Value == "" {
			return errors.Join(fmt.Errorf("CREDENTIALS: %s is empty", name), err)
		}
	}
	_, err = find(context.Background(), "health")
	return err
}
