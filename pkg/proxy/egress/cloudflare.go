package egress

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/intercept"
	egresspolicy "github.com/flanksource/telltale/pkg/proxy/policy"
)

// Cloudflare is the account a connection serves, and what its callers may do
// there.
type Cloudflare struct {
	Account  string
	Policies *cedar.Policies
	// DatabaseName looks up what a D1 database is called, or "" when there is
	// none with this ID. It is asked only when Policies know databases by name.
	DatabaseName func(ctx context.Context, id string) (string, error)
	// Worker is the one that runs this gateway, if one does. Nobody may change it through itself.
	Worker string
	// Transform changes requests before they are judged, and their responses.
	Transform *egresspolicy.HTTPTransform
	Evaluate  intercept.Evaluate
}

func (c *Cloudflare) interceptors() []intercept.Interceptor {
	if c.Transform == nil {
		return nil
	}
	return []intercept.Interceptor{{Name: "the gateway", Request: c.Transform.Request, Response: c.Transform.Response, Evaluate: c.Evaluate}}
}

func (c *Cloudflare) validate(policy endpoint.Policy) error {
	if c == nil || c.Account == "" || c.Policies == nil {
		return errors.New("cloudflare needs an account and Cedar policies")
	}
	if err := c.Policies.RequireActions(); err != nil {
		return fmt.Errorf("cloudflare: %w", err)
	}
	if c.Policies.ByName() && c.DatabaseName == nil {
		return errors.New("cloudflare: nothing here can look up the names of databases")
	}
	if policy.Inject.Mode != endpoint.InjectReplace {
		return errors.New("cloudflare needs inject.mode replace: what is sent is rebuilt, without the client's own credentials")
	}
	if c.Transform != nil && c.Evaluate == nil {
		return errors.New("nothing here can evaluate the transform")
	}
	return c.Transform.Validate()
}

// judge authorizes a request to Cloudflare, and sends on what was judged
// instead of what came.
func (r *route) judge(caller *identity.Caller, request *http.Request) Decision {
	name := r.policy.Name
	if caller == nil {
		return refuse(name, "no caller was verified")
	}
	access, upstream, err := cloudflare.Read(r.cloudflare.Account, request)
	if err != nil {
		decision := refuse(name, "%s", err)
		var refusal *cloudflare.Refusal
		if errors.As(err, &refusal) {
			decision.Status = refusal.Status
		}
		return decision
	}
	if own := r.cloudflare.Worker; own != "" && request.Method != http.MethodGet && access.Changes(own) {
		decision := refuse(name, "%s would change this gateway, which is only done by hand", access)
		decision.Access = &access
		return decision
	}
	if err := r.cloudflare.nameDatabases(request.Context(), &access); err != nil {
		decision := refuse(name, "a database's name could not be looked up")
		decision.Access, decision.Cause, decision.Status = &access, err, http.StatusBadGateway
		return decision
	}
	judged, err := r.cloudflare.Policies.Authorize(textClaims(caller), access)
	if err != nil {
		return refuse(name, "%s", err)
	}
	if !judged.Allow {
		decision := refuse(name, "%s may not %s", caller.Subject, access)
		decision.Access, decision.Rules = &access, judged.Rules
		return decision
	}
	return Decision{Endpoint: name, Upstream: upstream, transport: r.transport, Access: &access, Rules: judged.Rules, Reason: access.String()}
}

func (c *Cloudflare) nameDatabases(ctx context.Context, access *cloudflare.Access) error {
	if !c.Policies.ByName() {
		return nil
	}
	for _, id := range access.DatabaseIDs() {
		if access.Databases[id] != "" {
			continue
		}
		name, err := c.DatabaseName(ctx, id)
		if err != nil {
			return fmt.Errorf("look up the name of database %s: %w", id, err)
		}
		if access.Databases == nil {
			access.Databases = map[string]string{}
		}
		if name != "" {
			access.Databases[id] = name
		}
	}
	return nil
}

func textClaims(caller *identity.Caller) map[string]string {
	claims := map[string]string{}
	for name, value := range caller.Claims {
		if text, ok := value.(string); ok {
			claims[name] = text
		}
	}
	claims["sub"] = caller.Subject
	return claims
}
