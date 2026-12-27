//go:build js && wasm

// Command access-worker is the access broker of internal/accessbroker as a
// Cloudflare Worker. The runtime starts it afresh for each request.
package main

import (
	"context"
	"fmt"
	"net/http"
	"syscall/js"
	"time"

	"github.com/syumai/workers-go/cloudflare"

	"github.com/flanksource/telltale/internal/accessbroker"
	"github.com/flanksource/telltale/internal/cfworker"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/github"
)

func main() { cfworker.Serve(build, ready) }

func build() (http.Handler, error) {
	broker, policies, err := assemble()
	if err != nil {
		return nil, err
	}
	if err := compile(policies); err != nil {
		return nil, fmt.Errorf("policies.yaml: %w", err)
	}
	return broker, nil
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
	broker, _, err := assemble()
	if err != nil {
		return err
	}
	return broker.Ready(context.Background())
}

func assemble() (*accessbroker.Broker, []access.AccessPolicy, error) {
	settings, err := cfworker.Settings("POLICIES", "ADMINISTRATORS", "SIGN_IN")
	if err != nil {
		return nil, nil, err
	}
	policies, err := access.Load([]byte(settings["POLICIES"]))
	if err != nil {
		return nil, nil, fmt.Errorf("policies.yaml: %w", err)
	}
	if err := access.Validate(policies); err != nil {
		return nil, nil, fmt.Errorf("policies.yaml: %w", err)
	}
	apps, err := github.ParseApps(cloudflare.Getenv("GITHUB_APPS"))
	if err != nil {
		return nil, nil, fmt.Errorf("GITHUB_APPS: %w", err)
	}
	broker, err := accessbroker.New(accessbroker.Options{
		Environment: cfworker.Environment(), Transform: cfworker.Transform,
		Policies: func(context.Context) ([]access.AccessPolicy, error) { return policies, nil },
		GitHub:   &github.Issuer{Apps: apps, Sign: github.Secrets(cfworker.Secret), Transport: cfworker.Outside{}, Now: time.Now},
	})
	if err != nil {
		return nil, nil, err
	}
	if err := broker.Issuers.Check(policies); err != nil {
		return nil, nil, fmt.Errorf("policies.yaml has a role that this broker cannot open: %w", err)
	}
	return broker, policies, nil
}
