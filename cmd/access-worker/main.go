//go:build js && wasm

// Command access-worker is the access broker as a Cloudflare Worker: the sign-in
// of people, and pkg/access/broker over HTTP. The runtime starts it afresh for
// each request.
//
// It has no passkeys and signs no credentials yet, so a role that needs a second
// factor or an approver is never granted, and no grant can be redeemed.
package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/flanksource/telltale/internal/cfworker"
	"github.com/flanksource/telltale/internal/cfworker/callers"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/signin"
)

func main() { cfworker.Serve(build, ready) }

// parts are what the Worker is made of.
type parts struct {
	policies []access.AccessPolicy
	grants   *broker.Broker
	people   *signin.Server
	api      http.Handler
}

func build() (http.Handler, error) {
	p, err := assemble()
	if err != nil {
		return nil, err
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if signin.Handles(r.URL.Path) {
			p.people.ServeHTTP(w, r)
			return
		}
		p.api.ServeHTTP(w, r)
	}), nil
}

// ready reads the tables and what the sign-in provider publishes, and has the
// transforms of the policies compiled.
func ready() error {
	p, err := assemble()
	if err != nil {
		return err
	}
	ctx := context.Background()
	for i := range p.policies {
		if err := p.policies[i].CheckTransforms(func(expression string, variables []string) error {
			return cfworker.CheckTransform(ctx, expression, variables)
		}); err != nil {
			return fmt.Errorf("access policy %s: %w", p.policies[i].Name, err)
		}
	}
	return errors.Join(p.grants.Ready(ctx), p.people.Ready(ctx))
}

func assemble() (*parts, error) {
	settings, err := cfworker.Settings("POLICIES", "ADMINISTRATORS", "SIGN_IN")
	if err != nil {
		return nil, err
	}
	policies, err := access.Load([]byte(settings["POLICIES"]))
	if err != nil {
		return nil, fmt.Errorf("policies.yaml: %w", err)
	}
	if err := access.Validate(policies); err != nil {
		return nil, fmt.Errorf("policies.yaml: %w", err)
	}
	administrators, err := administrators(settings["ADMINISTRATORS"])
	if err != nil {
		return nil, err
	}
	issuers, err := callers.Issuers()
	if err != nil {
		return nil, err
	}
	options, err := callers.People()
	if err != nil {
		return nil, err
	}
	// Anybody has an account with a public provider.
	if len(options.Provider.Require) == 0 {
		return nil, errors.New(`SIGN_IN: say whose people may sign in with "require", such as {"hd": "example.com"}`)
	}
	grants, err := broker.New(broker.Options{
		Database: options.Database, Transform: cfworker.Transform,
		Policies: func(context.Context) ([]access.AccessPolicy, error) { return policies, nil },
		Administers: func(_ context.Context, caller *identity.Caller) (bool, error) {
			return slices.ContainsFunc(administrators, func(one policy.Principal) bool { return one.Matches(caller) }), nil
		},
	})
	if err != nil {
		return nil, err
	}
	commandLine := api.CommandLine(options.Address)
	options.Purpose, options.Lifetime = "ask for access as you", 12*time.Hour
	options.Client = func(_ context.Context, id string) (*oauth.Client, error) {
		if id != commandLine.ID {
			return nil, errors.New("only telltale's command line can sign in here")
		}
		return &commandLine, nil
	}
	options.Server = func(_ context.Context, name string) (bool, error) { return name == api.Audience, nil }
	// A sign-in gives nothing by itself, and approvers need one too, who may have
	// no role of their own.
	options.Permits = func(_ context.Context, caller *identity.Caller, _ string) (bool, error) {
		verified, _ := caller.Claims["email_verified"].(bool)
		return verified, nil
	}
	options.Proof = func(r *http.Request) (string, error) { return grants.Prove(r, options.Address, "") }
	people, err := signin.New(*options)
	if err != nil {
		return nil, fmt.Errorf("SIGN_IN: %w", err)
	}
	handler, err := api.New(api.Options{
		Broker: grants, Address: options.Address, Challenge: people.Challenge(api.Audience), Log: cfworker.Log[api.Entry],
		Verify: func(ctx context.Context, token string) (*identity.Caller, string, error) {
			if !signin.Issued(token) {
				caller, err := callers.Workload(issuers, token)
				return caller, "", err
			}
			caller, err := people.Caller(ctx, token, api.Audience)
			if err != nil {
				return nil, "", err
			}
			return caller, caller.Key, nil
		},
	})
	if err != nil {
		return nil, err
	}
	return &parts{policies: policies, grants: grants, people: people, api: handler}, nil
}

// administrators are ADMINISTRATORS: who can change the policies or deploy the
// Worker. They may not confirm a privileged role for themselves, so there is no
// going without them.
func administrators(raw string) ([]policy.Principal, error) {
	var listed []policy.Principal
	if err := json.Unmarshal([]byte(raw), &listed, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("ADMINISTRATORS: %w", err)
	}
	if len(listed) == 0 {
		return nil, errors.New("ADMINISTRATORS: there are none")
	}
	for i, one := range listed {
		if err := one.Validate(); err != nil {
			return nil, fmt.Errorf("ADMINISTRATORS[%d]: %w", i, err)
		}
	}
	return listed, nil
}
