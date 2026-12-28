//go:build js && wasm

// Command access-gateway-worker is pkg/access/gateway as a Cloudflare Worker: it
// opens the roles of the access broker that can be had by remote-proxy. The runtime
// starts it afresh for each request.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"syscall/js"

	"github.com/syumai/workers-go/cloudflare"

	"github.com/flanksource/telltale/internal/cfworker"
	"github.com/flanksource/telltale/internal/cfworker/held"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/ai"
	"github.com/flanksource/telltale/pkg/access/gateway"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/mcp"
)

func main() { cfworker.Serve(build, ready) }

// checked is the name in JavaScript, whose globals outlive a request, of whether
// the policies have been: they do not change without a deployment.
const checked = "telltaleAccessPoliciesChecked"

func build() (http.Handler, error) {
	settings, err := cfworker.Settings("POLICIES", "BROKER", "GATEWAY")
	if err != nil {
		return nil, err
	}
	broker, err := trusted(settings)
	if err != nil {
		return nil, err
	}
	policies, err := access.Load([]byte(settings["POLICIES"]))
	if err != nil {
		return nil, fmt.Errorf("policies.yaml: %w", err)
	}
	listed, err := held.Credentials()
	if err != nil {
		return nil, err
	}
	origins := map[string]string{}
	for name, one := range listed {
		origins[name] = one.Origin
	}
	options := gateway.Options{
		Policies: policies, Log: cfworker.Log[any],
		Verify: func(_ context.Context, raw string) (*identity.Caller, error) {
			return cfworker.Environment().Workload(broker, raw)
		},
		Upstreams: gateway.Headers{Origins: origins, Transport: cfworker.Outside{}, Read: func(_ context.Context, name, kind string) (mcp.Header, error) {
			one, known := listed[name]
			if !known {
				return mcp.Header{}, errors.New("CREDENTIALS does not have it")
			}
			if kind == ai.Anthropic && one.Header == "" {
				one.Header = "X-Api-Key"
			}
			return one.Read()
		}},
	}
	if !cloudflare.GetBinding("TRANSFORMS").IsUndefined() {
		options.Transform = cfworker.Transform
	}
	served, err := gateway.New(options)
	if err != nil {
		return nil, err
	}
	if !js.Global().Get(checked).Truthy() {
		held := access.Validate(policies)
		// A publisher may have found no role that can be served. By hand, it is a mistake.
		if len(policies) == 0 && cloudflare.Getenv("RELEASE") != "" {
			held = nil
		}
		if err := errors.Join(held, served.Check()); err != nil {
			return nil, fmt.Errorf("policies.yaml: %w", err)
		}
		js.Global().Set(checked, true)
	}
	return served, nil
}

// trusted is the broker as the only issuer of tokens for this gateway.
func trusted(settings map[string]string) ([]identity.Config, error) {
	broker := []identity.Config{{Name: "broker", Issuer: settings["BROKER"], Audience: settings["GATEWAY"]}}
	if err := identity.ValidateConfigs(broker); err != nil {
		return nil, fmt.Errorf("BROKER and GATEWAY: %w", err)
	}
	return broker, nil
}

// ready reads every credential and the broker's keys. It tries no credential.
func ready() error {
	settings, err := cfworker.Settings("BROKER", "GATEWAY")
	if err != nil {
		return err
	}
	broker, err := trusted(settings)
	if err != nil {
		return err
	}
	if _, err := identity.NewRegistry(broker, cfworker.Keys{}); err != nil {
		return fmt.Errorf("BROKER: %w", err)
	}
	return held.Ready()
}
