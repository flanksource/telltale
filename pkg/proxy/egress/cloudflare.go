package egress

import (
	"errors"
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
