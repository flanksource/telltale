// Package cedar decides with Cedar policies whether a caller may do what a
// request to Cloudflare's API would do.
package cedar

import (
	"errors"
	"fmt"
	"slices"

	cedargo "github.com/cedar-policy/cedar-go"

	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
)

// Policies are the rules of one Cedar document, each named by its @id.
type Policies struct {
	set     *cedargo.PolicySet
	forbids map[cedargo.PolicyID]bool
}

// Decision is what the policies made of one request. Rules are the ids of
// those that decided: the permits that allow it, or the forbids that refuse.
type Decision struct {
	Allow bool     `json:"allow"`
	Rules []string `json:"rules,omitempty"`
}

// Load reads a Cedar document, refusing a rule without its own @id: the id is
// how a decision is traced back to the rule that made it.
func Load(name string, document []byte) (*Policies, error) {
	list, err := cedargo.NewPolicyListFromBytes(name, document)
	if err != nil {
		return nil, fmt.Errorf("read policies: %w", err)
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("%s has no policies", name)
	}
	policies := &Policies{set: cedargo.NewPolicySet(), forbids: map[cedargo.PolicyID]bool{}}
	for _, policy := range list {
		id := cedargo.PolicyID(policy.Annotations()["id"])
		line := policy.Position().Line
		if id == "" {
			return nil, fmt.Errorf("%s line %d: the policy has no @id", name, line)
		}
		if !policies.set.Add(id, policy) {
			return nil, fmt.Errorf("%s line %d: @id %q is used twice", name, line, id)
		}
		policies.forbids[id] = policy.Effect() == cedargo.Forbid
	}
	return policies, nil
}

// Authorize decides whether the caller claims describe, whose subject is
// claims["sub"], may do access. The claims are the context, beside
// attachments and hostnames, which are always there, and key for an upload.
func (p *Policies) Authorize(claims map[string]string, access cloudflare.Access) (Decision, error) {
	if claims["sub"] == "" {
		return Decision{}, errors.New("the caller has no subject")
	}
	context := cedargo.RecordMap{}
	for name, value := range claims {
		context[cedargo.String(name)] = cedargo.String(value)
	}
	context["attachments"] = set(access.Attachments)
	context["hostnames"] = set(access.Hostnames)
	delete(context, "key")
	if access.Key != "" {
		context["key"] = cedargo.String(access.Key)
	}
	allowed, diagnostic := cedargo.Authorize(p.set, cedargo.EntityMap{}, cedargo.Request{
		Principal: cedargo.NewEntityUID("Job", cedargo.String(claims["sub"])),
		Action:    cedargo.NewEntityUID("Action", cedargo.String(access.Operation)),
		Resource:  cedargo.NewEntityUID(cedargo.EntityType(access.Resource.Type), cedargo.String(access.Resource.ID)),
		Context:   cedargo.NewRecord(context),
	})
	// Cedar skips a rule that fails to evaluate. For a permit that refuses;
	// for a forbid it would allow, so it counts as forbidding.
	var broken []string
	for _, failure := range diagnostic.Errors {
		if p.forbids[failure.PolicyID] {
			broken = append(broken, string(failure.PolicyID))
		}
	}
	if len(broken) > 0 {
		slices.Sort(broken)
		return Decision{Rules: broken}, nil
	}
	decision := Decision{Allow: allowed == cedargo.Allow}
	for _, reason := range diagnostic.Reasons {
		decision.Rules = append(decision.Rules, string(reason.PolicyID))
	}
	slices.Sort(decision.Rules)
	return decision, nil
}

func set(values []string) cedargo.Set {
	members := make([]cedargo.Value, 0, len(values))
	for _, value := range values {
		members = append(members, cedargo.String(value))
	}
	return cedargo.NewSet(members...)
}
