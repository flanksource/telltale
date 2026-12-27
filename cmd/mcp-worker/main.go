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
	"time"

	"github.com/syumai/workers-go/cloudflare"
	"github.com/syumai/workers-go/cloudflare/fetch"

	"github.com/flanksource/telltale/internal/cfworker"
	"github.com/flanksource/telltale/internal/cfworker/callers"
	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/mcp"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/signin"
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

// people is the sign-in server, or nil without SIGN_IN.
func people(gateway *mcp.Gateway) (*signin.Server, error) {
	options, err := callers.People()
	if options == nil {
		return nil, err
	}
	// A Worker's fetch reaches the public internet alone.
	documents := oauth.NewDocuments(options.Provider.Transport)
	options.Suffix, options.Purpose, options.Lifetime = "/mcp", "use its tools that the policies here allow you", 30*24*time.Hour
	options.Client, options.Server, options.Permits = documents.Resolve, gateway.Has, gateway.Permits
	server, err := signin.New(*options)
	if err != nil {
		return nil, fmt.Errorf("SIGN_IN: %w", err)
	}
	return server, nil
}

func build() (http.Handler, error) {
	settings, err := cfworker.Settings("POLICY")
	if err != nil {
		return nil, err
	}
	trusted, err := callers.Issuers()
	if err != nil {
		return nil, err
	}
	policies, err := cedar.Load("policy.cedar", []byte(settings["POLICY"]))
	if err != nil {
		return nil, err
	}
	listed, err := credentials()
	if err != nil {
		return nil, err
	}
	var server *signin.Server
	gateway, err := mcp.New(mcp.Options{
		Find: find, Policies: policies, Log: cfworker.Log[mcp.Entry], Transform: cfworker.Transform,
		Transport: fetch.NewClient().HTTPClient(fetch.RedirectModeManual).Transport,
		Credential: func(_ context.Context, name string) (mcp.Header, error) {
			known, ok := listed[name]
			if !ok {
				return mcp.Header{}, errors.New("CREDENTIALS does not have it")
			}
			return known.read()
		},
		Challenge: func(name string) string {
			if server == nil {
				return "Bearer"
			}
			return server.Challenge(name)
		},
		Verify: func(ctx context.Context, raw, name string) (*identity.Caller, error) {
			if server != nil && signin.Issued(raw) {
				return server.Caller(ctx, raw, name)
			}
			return callers.Workload(trusted, raw)
		},
	})
	if err != nil {
		return nil, err
	}
	if server, err = people(gateway); err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if server != nil && signin.Handles(r.URL.Path) {
			server.ServeHTTP(w, r)
			return
		}
		gateway.ServeHTTP(w, r)
	}), nil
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

func (c credential) read() (mcp.Header, error) {
	value, err := cfworker.Secret(c.Secret)
	if c.Header != "" {
		return mcp.Header{Origin: c.Origin, Name: c.Header, Value: value}, err
	}
	return mcp.Header{Origin: c.Origin, Name: "Authorization", Prefix: "Bearer ", Value: value}, err
}

// ready reads the database, every credential and what the sign-in provider
// publishes. It tries no credential.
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
	if _, err := find(context.Background(), "health"); err != nil {
		return err
	}
	server, err := people(new(mcp.Gateway))
	if server == nil {
		return err
	}
	return server.Ready(context.Background())
}
