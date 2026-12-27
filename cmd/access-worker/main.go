//go:build js && wasm

// Command access-worker is the access broker as a Cloudflare Worker: the sign-in
// of people, and pkg/access/broker over HTTP. The runtime starts it afresh for
// each request.
//
// It has no passkeys yet, so a role that needs a second factor or an approver is
// never granted.
package main

import (
	"context"
	"crypto/rsa"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"syscall/js"
	"time"

	"github.com/syumai/workers-go/cloudflare"

	"github.com/flanksource/telltale/internal/cfworker"
	"github.com/flanksource/telltale/internal/cfworker/callers"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/delivery"
	"github.com/flanksource/telltale/pkg/access/issuer"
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
	issuer   *issuer.Issuer
	api      http.Handler
}

func build() (http.Handler, error) {
	p, err := assemble()
	if err != nil {
		return nil, err
	}
	if err := compile(p.policies); err != nil {
		return nil, fmt.Errorf("policies.yaml: %w", err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case issuer.Handles(r.URL.Path):
			p.issuer.ServeHTTP(w, r)
		case signin.Handles(r.URL.Path):
			p.people.ServeHTTP(w, r)
		default:
			p.api.ServeHTTP(w, r)
		}
	}), nil
}

// compiled is the name in JavaScript, whose globals outlive a request, of whether
// the transforms have been: neither they nor the bindings change without a
// deployment.
const compiled = "telltaleTransformsCompiled"

// compile has the Worker bound as TRANSFORMS compile those of the policies, once
// for each time that the runtime loads this one.
func compile(policies []access.AccessPolicy) error {
	if js.Global().Get(compiled).Truthy() {
		return nil
	}
	for i := range policies {
		if err := policies[i].CheckTransforms(func(expression string, variables []string) error {
			return cfworker.CheckTransform(context.Background(), expression, variables)
		}); err != nil {
			return fmt.Errorf("access policy %s: %w", policies[i].Name, err)
		}
	}
	js.Global().Set(compiled, true)
	return nil
}

// ready reads the tables and what the sign-in provider publishes.
func ready() error {
	p, err := assemble()
	if err != nil {
		return err
	}
	ctx := context.Background()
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
	signer, err := signing(options.Address)
	if err != nil {
		return nil, err
	}
	if options.Groups, err = callers.Groups(func(_ context.Context, audience string) (string, error) {
		return signer.Sign(issuer.Token{Subject: "service:groups", Audience: audience, Until: time.Now().Add(5 * time.Minute)})
	}); err != nil {
		return nil, err
	}
	credentials, err := deliveries(signer, policies)
	if err != nil {
		return nil, err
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
		Broker: grants, Address: options.Address, Deliver: credentials.Deliver, Challenge: people.Challenge(api.Audience), Log: cfworker.Log[api.Entry],
		Verify: func(ctx context.Context, token string) (*identity.Caller, string, error) {
			caller, err := verify(ctx, people, issuers, token)
			if errors.Is(err, callers.ErrOutage) {
				err = api.Unavailable(err)
			}
			if err != nil {
				return nil, "", err
			}
			return caller, caller.Key, nil
		},
	})
	if err != nil {
		return nil, err
	}
	return &parts{policies: policies, grants: grants, people: people, issuer: signer, api: handler}, nil
}

func verify(ctx context.Context, people *signin.Server, issuers []identity.Config, token string) (*identity.Caller, error) {
	if signin.Issued(token) {
		return people.Caller(ctx, token, api.Audience)
	}
	return callers.Workload(issuers, token)
}

// signing is the issuer whose key is SIGNING_KEY. OTHER_SIGNING_KEY is published
// beside it, for the time that one replaces the other.
func signing(address string) (*issuer.Issuer, error) {
	names := []string{"SIGNING_KEY"}
	if other := "OTHER_SIGNING_KEY"; !cloudflare.GetBinding(other).IsUndefined() {
		names = append(names, other)
	}
	var keys []*rsa.PrivateKey
	for _, name := range names {
		text, err := cfworker.Secret(name)
		if err != nil {
			return nil, err
		}
		key, err := issuer.ParseKey(text)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		keys = append(keys, key)
	}
	return issuer.New(issuer.Options{Address: address, Keys: keys})
}

// deliveries are to AWS, to the clusters that CLUSTERS describes by name, and to
// GitHub with the Apps of GITHUB_APPS.
func deliveries(signer *issuer.Issuer, policies []access.AccessPolicy) (*delivery.Delivery, error) {
	clusters := map[string]delivery.Cluster{}
	if raw := cloudflare.Getenv("CLUSTERS"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &clusters, json.RejectUnknownMembers(true)); err != nil {
			return nil, fmt.Errorf("CLUSTERS: %w", err)
		}
	}
	apps, err := githubApps(cloudflare.Getenv("GITHUB_APPS"))
	if err != nil {
		return nil, fmt.Errorf("GITHUB_APPS: %w", err)
	}
	made, err := delivery.New(delivery.Options{Issuer: signer, Clusters: clusters, Apps: apps, Transport: cfworker.Outside{}})
	if err != nil {
		return nil, fmt.Errorf("CLUSTERS or GITHUB_APPS: %w", err)
	}
	if err := made.Check(policies); err != nil {
		return nil, fmt.Errorf("CLUSTERS or GITHUB_APPS: %w", err)
	}
	return made, nil
}

// githubApps are by the name that policies give them as a credential. Each says
// where its key is, which is read for each token.
func githubApps(raw string) (map[string]delivery.App, error) {
	if raw == "" {
		return nil, nil
	}
	var listed map[string]struct {
		ClientID       string `json:"client_id"`
		InstallationID int64  `json:"installation_id"`
		Key            string `json:"key"`
	}
	if err := json.Unmarshal([]byte(raw), &listed, json.RejectUnknownMembers(true)); err != nil {
		// The error could quote a key that somebody put here.
		return nil, errors.New("it is not a JSON object with a client_id, an installation_id and a key for each App")
	}
	apps := map[string]delivery.App{}
	for name, one := range listed {
		if one.Key == "" || strings.Contains(one.Key, "PRIVATE KEY") {
			return nil, fmt.Errorf("%q: key must name a secret, and not be one", name)
		}
		apps[name] = delivery.App{ClientID: one.ClientID, InstallationID: one.InstallationID, Key: func() (string, error) { return cfworker.Secret(one.Key) }}
	}
	return apps, nil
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
