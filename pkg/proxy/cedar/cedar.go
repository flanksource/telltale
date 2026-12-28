// Package cedar decides with Cedar policies whether a caller may do what a
// request would do, such as one to Cloudflare's API.
package cedar

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	cedargo "github.com/cedar-policy/cedar-go"

	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

// Policies are the rules of one Cedar document, each named by its @id.
type Policies struct {
	set     *cedargo.PolicySet
	forbids map[cedargo.PolicyID]bool
	// byName is whether a rule may know a database by its name.
	byName bool
	// above are levels that each have to allow a request too.
	above []*Policies
	// prefix comes before the names of Cloudflare's actions.
	prefix string
}

// Decision is what the policies made of one request. Rules are the ids of
// those that decided: the permits that allow it, or the forbids that refuse.
type Decision struct {
	Allow bool     `json:"allow"`
	Rules []string `json:"rules,omitempty"`
}

// Quote writes a string as Cedar has it.
func Quote(text string) string { return string(cedargo.String(text).MarshalCedar()) }

// New is no policies at all, which permit nothing.
func New() *Policies {
	return &Policies{set: cedargo.NewPolicySet(), forbids: map[cedargo.PolicyID]bool{}}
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
	policies := New()
	policies.byName = bytes.Contains(document, []byte("D1DatabaseName")) || bytes.Contains(document, []byte("attachments_by_name"))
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

// With is p and other's rules together, whose ids get prefix. What either
// forbids stays forbidden.
func (p *Policies) With(prefix string, other *Policies) (*Policies, error) {
	both := New()
	both.byName = p.byName || other.byName
	both.above = slices.Concat(p.above, other.above)
	for id, policy := range p.set.All() {
		both.set.Add(id, policy)
		both.forbids[id] = p.forbids[id]
	}
	for id, policy := range other.set.All() {
		named := cedargo.PolicyID(prefix) + id
		if !both.set.Add(named, policy) {
			return nil, fmt.Errorf("@id %q is used twice", named)
		}
		both.forbids[named] = other.forbids[id]
	}
	return both, nil
}

// Within is p where each level above has to allow a request too. Together in one
// set, a permit of p would undo a limit in a permit of theirs.
func (p *Policies) Within(above ...*Policies) *Policies {
	inner := *p
	inner.above = slices.Concat(p.above, above)
	for _, level := range above {
		inner.byName = inner.byName || level.byName
	}
	return &inner
}

// Prefixed is p for rules that name Cloudflare's actions with what comes before
// them, such as cloudflare:d1:write. The groups of every target stay as they are.
func (p *Policies) Prefixed(prefix string) *Policies {
	named := *p
	named.prefix = prefix
	return &named
}

func (p *Policies) action(name string) cedargo.EntityUID {
	if !slices.Contains(endpoint.Groups, name) {
		name = p.prefix + name
	}
	return cedargo.NewEntityUID("Action", cedargo.String(name))
}

// ByName is whether the policies need the names of D1 databases.
func (p *Policies) ByName() bool { return p.byName }

// Scope is which actions one rule is for: those named, alone or as a group, or
// Every one.
type Scope struct {
	ID      string
	Permit  bool
	Every   bool
	Actions []string
	// Principal is the only type of caller that the rule is for, or empty if its scope
	// does not say one.
	Principal string
}

// Scopes are the scopes of all rules, in the order of their ids.
func (p *Policies) Scopes() ([]Scope, error) {
	var scopes []Scope
	for id, policy := range p.set.All() {
		text, err := policy.MarshalJSON()
		if err != nil {
			return nil, fmt.Errorf("@id %q: %w", id, err)
		}
		type action struct {
			ID string `json:"id"`
		}
		var rule struct {
			Action struct {
				Op       string   `json:"op"`
				Entity   *action  `json:"entity"`
				Entities []action `json:"entities"`
			} `json:"action"`
			Principal struct {
				Op     string `json:"op"`
				Type   string `json:"entity_type"`
				Entity *struct {
					Type string `json:"type"`
				} `json:"entity"`
			} `json:"principal"`
		}
		if err := json.Unmarshal(text, &rule); err != nil {
			return nil, fmt.Errorf("@id %q: %w", id, err)
		}
		scope := Scope{ID: string(id), Permit: policy.Effect() == cedargo.Permit, Every: rule.Action.Op == "All", Principal: rule.Principal.Type}
		if rule.Principal.Op == "==" && rule.Principal.Entity != nil {
			scope.Principal = rule.Principal.Entity.Type
		}
		if rule.Action.Entity != nil {
			scope.Actions = append(scope.Actions, rule.Action.Entity.ID)
		}
		for _, entity := range rule.Action.Entities {
			scope.Actions = append(scope.Actions, entity.ID)
		}
		scopes = append(scopes, scope)
	}
	slices.SortFunc(scopes, func(a, b Scope) int { return strings.Compare(a.ID, b.ID) })
	return scopes, nil
}

// RequireActions refuses a rule that permits every action, or a group that cuts
// across targets, such as Action::"write". Cloudflare's API has thousands, and
// each release of telltale adds some.
func (p *Policies) RequireActions() error {
	scopes, err := p.Scopes()
	if err != nil {
		return err
	}
	for _, scope := range scopes {
		if scope.Permit && slices.ContainsFunc(scope.Actions, func(action string) bool { return slices.Contains(endpoint.Groups, action) }) {
			return fmt.Errorf("@id %q permits a group of every target's actions, which is for a forbid: name those it is for, such as action in [Action::\"d1:write\"]", scope.ID)
		}
		if scope.Permit && scope.Every {
			return fmt.Errorf("@id %q permits every action: name those it is for, such as action in [Action::\"d1:write\"]", scope.ID)
		}
	}
	return nil
}

// Authorize decides whether caller may do access. Its claims are the context,
// beside what the request says, in the fields of
// hack/cloudflareops/base.cedarschema.
func (p *Policies) Authorize(caller *identity.Caller, access cloudflare.Access) (Decision, error) {
	if caller == nil || caller.Subject == "" {
		return Decision{}, errors.New("the caller has no subject")
	}
	details := access.Details
	if details == nil {
		details = &cloudflare.Details{}
	}
	context := cedargo.RecordMap{}
	for name, value := range caller.Claims {
		if text, ok := value.(string); ok {
			context[cedargo.String(name)] = cedargo.String(text)
		}
	}
	context["sub"] = cedargo.String(caller.Subject)
	who, entities := principal.Of(caller)
	values := func(id string, given map[string]string) cedargo.EntityUID {
		uid := cedargo.NewEntityUID("Values", cedargo.String(id))
		tags := cedargo.RecordMap{}
		for name, value := range given {
			tags[cedargo.String(name)] = cedargo.String(value)
		}
		entities[uid] = cedargo.Entity{UID: uid, Tags: cedargo.NewRecord(tags)}
		return uid
	}
	context["attachments"] = set(access.Attachments)
	context["attachments_by_name"] = set(byName(access))
	context["hostnames"] = set(access.Hostnames)
	context["path"] = cedargo.String(details.Path)
	context["query"] = values("query", details.Query)
	context["fields"] = set(details.Fields)
	context["body"] = values("body", details.Body)
	delete(context, "key")
	if access.Key != "" {
		context["key"] = cedargo.String(access.Key)
	}

	action := p.action(access.Operation)
	var groups []cedargo.EntityUID
	for _, group := range details.Groups {
		groups = append(groups, p.action(group))
	}
	entities[action] = cedargo.Entity{UID: action, Parents: cedargo.NewEntityUIDSet(groups...)}

	resource := cedargo.NewEntityUID(cedargo.EntityType(access.Resource.Type), cedargo.String(access.Resource.ID))
	if name := access.Databases[access.Resource.ID]; name != "" && access.Resource.Type == "D1Database" {
		entities[resource] = cedargo.Entity{UID: resource, Parents: cedargo.NewEntityUIDSet(cedargo.NewEntityUID("D1DatabaseName", cedargo.String(name)))}
	}
	return p.Decide(entities, cedargo.Request{
		Principal: who,
		Action:    action,
		Resource:  resource,
		Context:   cedargo.NewRecord(context),
	}), nil
}

// byName is what a request attaches, with each database by its name.
func byName(access cloudflare.Access) []string {
	named := slices.Clone(access.Attachments)
	for i, attachment := range named {
		if id, ok := strings.CutPrefix(attachment, "d1:"); ok && access.Databases[id] != "" {
			named[i] = "d1:" + access.Databases[id]
		}
	}
	return named
}

// Decide is the policies' decision over one request, with the entities it
// names. A refusal has the rules of the level that refused.
func (p *Policies) Decide(entities cedargo.EntityMap, request cedargo.Request) Decision {
	decision := p.decide(entities, request)
	for _, level := range p.above {
		if !decision.Allow {
			return decision
		}
		next := level.Decide(entities, request)
		if next.Allow {
			next.Rules = slices.Concat(decision.Rules, next.Rules)
			slices.Sort(next.Rules)
		}
		decision = next
	}
	return decision
}

func (p *Policies) decide(entities cedargo.EntityMap, request cedargo.Request) Decision {
	allowed, diagnostic := cedargo.Authorize(p.set, entities, request)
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
		return Decision{Rules: broken}
	}
	decision := Decision{Allow: allowed == cedargo.Allow}
	for _, reason := range diagnostic.Reasons {
		decision.Rules = append(decision.Rules, string(reason.PolicyID))
	}
	slices.Sort(decision.Rules)
	return decision
}

func set(values []string) cedargo.Set {
	members := make([]cedargo.Value, 0, len(values))
	for _, value := range values {
		members = append(members, cedargo.String(value))
	}
	return cedargo.NewSet(members...)
}
