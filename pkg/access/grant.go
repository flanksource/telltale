package access

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	cedargo "github.com/cedar-policy/cedar-go"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

// Offers are the roles that a caller can have, in the policy's order. Cedar has
// not been asked yet: see Decide.
func (p *AccessPolicy) Offers(caller *identity.Caller) []*Role {
	if caller == nil || principal.Person(caller) != (p.Spec.Callers != Workloads) || !matches(p.Spec.Principals, caller) {
		return nil
	}
	var roles []*Role
	for i := range p.Spec.Roles {
		roles = append(roles, &p.Spec.Roles[i])
	}
	return roles
}

func matches(principals []policy.Principal, caller *identity.Caller) bool {
	return slices.ContainsFunc(principals, func(matcher policy.Principal) bool { return matcher.Matches(caller) })
}

// Ask is a step in the life of a grant that somebody wants to take.
type Ask struct {
	// Action is one of the grant's, such as ActionRequest.
	Action string
	Role   string
	// Caller is who takes the step: for ActionApprove, the approver.
	Caller *identity.Caller
	// Requester is whose grant it is, for ActionApprove alone.
	Requester *identity.Caller
	Reason    string
	Duration  time.Duration
	Access    credential.Access
	// Administers is whether the requester can change the access policies.
	Administers bool
}

// Decide says whether a step may be taken. Without an error, the decision has
// the ids of the Cedar rules that made it. An error is a refusal that Cedar was
// not asked about, and that no rule can lift.
//
// It does not check second factors, which are for whoever holds the grant.
func (p *AccessPolicy) Decide(deployment *cedar.Policies, ask Ask) (cedar.Decision, error) {
	role, err := p.allows(ask)
	if err != nil {
		return cedar.Decision{}, err
	}
	levels, err := p.levels(deployment, role, onGrants)
	if err != nil {
		return cedar.Decision{}, err
	}
	kind, _, err := role.Chosen()
	if err != nil {
		return cedar.Decision{}, err
	}
	who, entities := principal.Of(ask.Caller)
	context := cedargo.RecordMap{
		"reason": cedargo.String(strings.TrimSpace(ask.Reason)), "minutes": cedargo.Long(ask.Duration / time.Minute),
		"access": cedargo.String(ask.Access), "client": cedargo.String(ask.Caller.Client),
	}
	if ask.Requester != nil {
		requester, more := principal.Of(ask.Requester)
		maps.Copy(entities, more)
		context["requester"] = requester
	}
	resource := cedargo.NewEntityUID("Role", cedargo.String(role.Name))
	entities[resource] = cedargo.Entity{UID: resource, Attributes: cedargo.NewRecord(cedargo.RecordMap{
		"target": cedargo.String(kind), "approval": cedargo.String(role.Approval),
		"privileged": cedargo.Boolean(role.Privileged), "emergency": cedargo.Boolean(role.Emergency),
	})}
	request := cedargo.Request{
		Principal: who, Action: cedargo.NewEntityUID("Action", cedargo.String(ask.Action)), Resource: resource, Context: cedargo.NewRecord(context),
	}
	var permits []string
	for _, level := range levels {
		decision := level.Decide(entities, request)
		if !decision.Allow {
			return decision, nil
		}
		permits = append(permits, decision.Rules...)
	}
	slices.Sort(permits)
	return cedar.Decision{Allow: true, Rules: slices.Compact(permits)}, nil
}

// allows are the rules that Cedar cannot change.
func (p *AccessPolicy) allows(ask Ask) (*Role, error) {
	if ask.Caller == nil || !slices.Contains(grantActions, ask.Action) {
		return nil, fmt.Errorf("a grant needs a caller and one of %s, not %q", strings.Join(grantActions, ", "), ask.Action)
	}
	holder := ask.Caller
	if ask.Action == ActionApprove {
		if holder = ask.Requester; holder == nil {
			return nil, errors.New("an approval needs who it is for")
		}
	}
	offers := p.Offers(holder)
	at := slices.IndexFunc(offers, func(role *Role) bool { return role.Name == ask.Role })
	if at < 0 {
		return nil, fmt.Errorf("role %q is not offered to them", ask.Role)
	}
	role := offers[at]
	limit := role.Longest()
	switch {
	case ask.Duration <= 0 || ask.Duration > limit:
		return nil, fmt.Errorf("role %s can last up to %s, not %s", role.Name, limit, ask.Duration)
	case len(role.Access) == 0 && ask.Access != "", len(role.Access) > 0 && !slices.Contains(role.Access, ask.Access):
		return nil, fmt.Errorf("role %s cannot be had by access %q", role.Name, ask.Access)
	case role.Approval != Auto && strings.TrimSpace(ask.Reason) == "":
		return nil, fmt.Errorf("role %s needs a reason", role.Name)
	case role.Privileged && role.Approval == SelfTwoFactor && !role.Emergency && ask.Administers:
		return nil, fmt.Errorf("role %s is privileged, and whoever administers the policies cannot approve that for themselves: they need a two-man role", role.Name)
	}
	if ask.Action == ActionApprove {
		return role, role.approvedBy(ask.Caller, ask.Requester)
	}
	return role, nil
}

// approvedBy refuses an approver who is not one, or who asked for it.
func (r *Role) approvedBy(approver, requester *identity.Caller) error {
	switch {
	case r.Approval != TwoMan:
		return fmt.Errorf("role %s is not one that somebody else approves", r.Name)
	case !principal.Person(approver):
		return errors.New("only a person can approve")
	case same(approver, requester):
		return errors.New("nobody can approve what they asked for")
	case !matches(r.Approvers, approver):
		return fmt.Errorf("they are not an approver of role %s", r.Name)
	}
	return nil
}

// same reports whether two callers are one person, also when they signed in
// with two providers under one address.
func same(a, b *identity.Caller) bool {
	if a.Provider == b.Provider && a.Subject == b.Subject {
		return true
	}
	first, _ := a.Claims["email"].(string)
	second, _ := b.Claims["email"].(string)
	return first != "" && strings.EqualFold(first, second)
}

const (
	// ceiling lets a grant have all that its typed role does. It stands in for
	// a level that has no permit of its own for grants.
	ceiling = `@id("telltale/role")
permit (principal, action in [Action::"` + ActionRequest + `", Action::"` + ActionApprove + `", Action::"` + ActionRedeem + `", Action::"` + ActionRenew + `"], resource);`
	// nothing is what a level that has one starts from.
	nothing = `@id("telltale/none") forbid (principal, action, resource) when { false };`

	// everything and session are the same for requests. A gateway keeps a role
	// within its limits by itself, and a session with an MCP server does nothing.
	everything = `@id("telltale/role") permit (principal, action, resource);`
	session    = `@id("telltale/session") permit (principal, action == Action::"mcp:connect", resource);`
)

// about is which decisions rules are for.
type about struct {
	// open is what a level starts from that permits none of them by itself, and
	// closed what one starts from that does.
	open, closed string
	permits      func(rules) bool
}

var (
	onGrants   = about{ceiling, nothing, func(r rules) bool { return r.permitsGrants }}
	onRequests = about{everything, session, func(r rules) bool { return r.permitsRequests }}
)

// OnRequests are the rules on requests of a role: the deployment's, the policy's
// and the role's own. Each has to allow a request.
func (p *AccessPolicy) OnRequests(deployment *cedar.Policies, role *Role) ([]*cedar.Policies, error) {
	return p.levels(deployment, role, onRequests)
}

// levels are the rules of a role: the deployment's, the policy's and the role's
// own. Each has to allow what they are about. Together in one set, a permit of
// the role would undo a limit in a permit of the policy.
func (p *AccessPolicy) levels(deployment *cedar.Policies, role *Role, of about) ([]*cedar.Policies, error) {
	kind, _, err := role.Chosen()
	if err != nil {
		return nil, err
	}
	all := rules{}
	if deployment != nil {
		if all, err = describe(deployment, ""); err != nil {
			return nil, fmt.Errorf("the deployment's policies: %w", err)
		}
	}
	every, err := load(p.Spec.Policy, "")
	if err != nil {
		return nil, fmt.Errorf("spec.policy: %w", err)
	}
	own, err := load(role.Policy, kind)
	if err != nil {
		return nil, fmt.Errorf("role %s: policy: %w", role.Name, err)
	}
	var levels []*cedar.Policies
	for _, level := range []struct {
		prefix string
		rules  rules
	}{{"", all}, {p.Name + "/", every}, {p.Name + "/" + role.Name + "/", own}} {
		base := of.open
		if of.permits(level.rules) {
			base = of.closed
		}
		policies, err := cedar.Load("telltale", []byte(base))
		if err != nil {
			return nil, err
		}
		if level.rules.policies != nil {
			if policies, err = policies.With(level.prefix, level.rules.policies); err != nil {
				return nil, err
			}
		}
		levels = append(levels, policies)
	}
	return levels, nil
}
