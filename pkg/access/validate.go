package access

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

const (
	// longest is how long any grant can last: as long as a sign-in.
	longest = 12 * time.Hour
	// longestEmergency is how long one that nobody else agreed to can last.
	longestEmergency = time.Hour
)

// Validate is the static check of a policy. What it refuses cannot be allowed
// from Cedar. It compiles no CEL: see CheckTransforms.
func (p *AccessPolicy) Validate() error {
	var errs []error
	if strings.TrimSpace(p.Name) == "" {
		errs = append(errs, errors.New("metadata.name is required"))
	}
	if p.Spec.Callers != "" {
		errs = append(errs, credential.Known("spec.callers", p.Spec.Callers, People, Workloads))
	}
	errs = append(errs, matchers("spec.principals", p.Spec.Principals))
	if len(p.Spec.Principals) == 0 {
		errs = append(errs, errors.New("spec.principals is required: name at least one"))
	}
	if len(p.Spec.Roles) == 0 {
		errs = append(errs, errors.New("spec.roles is required: name at least one"))
	}
	every, err := load(p.Spec.Policy, "")
	if err != nil {
		errs = append(errs, fmt.Errorf("spec.policy: %w", err))
	}
	errs = append(errs, p.validateTransform())
	names := map[string]bool{}
	for i := range p.Spec.Roles {
		role := &p.Spec.Roles[i]
		if names[role.Name] {
			errs = append(errs, fmt.Errorf("spec.roles[%d]: name %q is used twice", i, role.Name))
		}
		names[role.Name] = true
		if err := role.validate(p.Spec, every); err != nil {
			errs = append(errs, fmt.Errorf("role %q: %w", role.Name, err))
		}
	}
	return errors.Join(errs...)
}

// Validate checks policies that one broker has, each and together. Their
// transforms are left to CheckTransforms.
func Validate(policies []AccessPolicy) error {
	if len(policies) == 0 {
		return errors.New("there are no access policies")
	}
	errs := []error{CheckNames(policies)}
	for i := range policies {
		if err := policies[i].Validate(); err != nil {
			errs = append(errs, fmt.Errorf("access policy %s: %w", policies[i].Name, err))
		}
	}
	return errors.Join(errs...)
}

// CheckNames refuses policies that one broker cannot have together. The
// credential of a grant says only the name of its role, so with that name in two
// policies, the one that is easier to get would open the other's target too.
func CheckNames(policies []AccessPolicy) error {
	var errs []error
	named, roles := map[string]bool{}, map[string]string{}
	for i := range policies {
		name := policies[i].Name
		if named[name] {
			errs = append(errs, fmt.Errorf("two policies are named %q", name))
			continue
		}
		named[name] = true
		for _, role := range policies[i].Spec.Roles {
			if other, taken := roles[role.Name]; taken && other != name {
				errs = append(errs, fmt.Errorf("role %q is in the policies %s and %s: a credential says only the name of its role", role.Name, other, name))
				continue
			}
			roles[role.Name] = name
		}
	}
	return errors.Join(errs...)
}

func (p *AccessPolicy) validateTransform() error {
	transform := p.Spec.Transform
	switch {
	case transform == nil:
		return nil
	case *transform == Transform{}:
		return errors.New("spec.transform has no expression")
	case transform.Tools != "" && !slices.ContainsFunc(p.Spec.Roles, func(role Role) bool { return role.MCP != nil }):
		return errors.New("spec.transform.tools is for MCP servers, and no role has one")
	}
	return nil
}

func matchers(field string, principals []policy.Principal) error {
	var errs []error
	for i, principal := range principals {
		if err := principal.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("%s[%d]: %w", field, i, err))
		}
	}
	return errors.Join(errs...)
}

func (r *Role) validate(spec Spec, every rules) error {
	var errs []error
	if !policy.ValidMCPName(r.Name) {
		errs = append(errs, errors.New("name: use lowercase letters, digits and hyphens"))
	}
	kind, target, err := r.Chosen()
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	if err := target.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", kind, err))
	}
	support := target.Supports()
	if why := support.Privileged; why != "" && !r.Privileged {
		errs = append(errs, fmt.Errorf("mark it privileged: %s", why))
	}
	errs = append(errs, r.validateApproval(spec.Callers), r.validateDuration(), r.validateLifetime(kind, support.Lifetime), r.validateAccess(kind, support.Access, spec.Callers))
	return errors.Join(append(errs, r.validateRules(kind, support.Access, spec, every))...)
}

func (r *Role) validateApproval(callers Callers) error {
	errs := []error{credential.Known("approval", r.Approval, Auto, Self, SelfTwoFactor, TwoMan), matchers("approvers", r.Approvers)}
	if callers == Workloads {
		if r.Approval != Auto {
			errs = append(errs, fmt.Errorf("approval %s needs a person: a workload can only have auto; use GitHub's environment approvals to involve somebody", r.Approval))
		}
	} else if r.Privileged && (r.Approval == Auto || r.Approval == Self) {
		errs = append(errs, fmt.Errorf("approval %s is not enough for a privileged role: use self-2fa or two-man", r.Approval))
	}
	if r.Emergency && r.Approval != SelfTwoFactor {
		errs = append(errs, errors.New("emergency goes with approval self-2fa: it starts without anybody else"))
	}
	switch needed := r.Approval == TwoMan || r.Emergency; {
	case needed && len(r.Approvers) == 0:
		errs = append(errs, errors.New("approvers is required: name who can approve it, or is told of an emergency"))
	case !needed && len(r.Approvers) > 0:
		errs = append(errs, fmt.Errorf("approvers has no effect with approval %s", r.Approval))
	}
	return errors.Join(errs...)
}

func (r *Role) validateDuration() error {
	if r.MaxDuration == "" {
		if r.Approval == Auto {
			return nil
		}
		return errors.New("maxDuration is required unless approval is auto")
	}
	duration, err := time.ParseDuration(r.MaxDuration)
	limit := longest
	if r.Emergency {
		limit = longestEmergency
	}
	if err != nil || duration < time.Minute || duration > limit {
		return fmt.Errorf("maxDuration %q is not between 1m and %s", r.MaxDuration, limit)
	}
	return nil
}

// validateLifetime refuses to give away a credential that would last longer than
// any grant of the role.
func (r *Role) validateLifetime(kind string, lifetime time.Duration) error {
	if lifetime <= r.Longest() || !slices.ContainsFunc(r.Access, func(access credential.Access) bool { return !access.Proxied() }) {
		return nil
	}
	return fmt.Errorf("maxDuration must be at least %s with access install or install-auto: a token of %s always lasts that long", lifetime, kind)
}

func (r *Role) validateAccess(kind string, possible []credential.Access, callers Callers) error {
	if len(possible) == 0 {
		if callers == Workloads {
			return errors.New("it raises a person's own account, which a workload does not have")
		}
		if len(r.Access) > 0 {
			return errors.New("access has no effect: it raises the person's own account, so there is nothing to deliver")
		}
		return nil
	}
	if len(r.Access) == 0 {
		return fmt.Errorf("access is required: one or more of %s", join(possible))
	}
	var errs []error
	for i, access := range r.Access {
		switch {
		case slices.Contains(r.Access[:i], access):
			errs = append(errs, fmt.Errorf("access %s is there twice", access))
		case !slices.Contains(possible, access):
			errs = append(errs, fmt.Errorf("access %q is not possible for %s: use %s", access, kind, join(possible)))
		case callers == Workloads && (access == credential.LocalProxy || access == credential.InstallAuto):
			errs = append(errs, fmt.Errorf("access %s needs a laptop's agent, which a workload does not have", access))
		}
	}
	return errors.Join(errs...)
}

// validateRules refuses rules on requests that telltale would never see. Once a
// tool holds a credential, or a person's own account has the role, nothing
// passes through here.
func (r *Role) validateRules(kind string, possible []credential.Access, spec Spec, every rules) error {
	var errs []error
	own, err := load(r.Policy, kind)
	if err != nil {
		errs = append(errs, fmt.Errorf("policy: %w", err))
	}
	switch {
	case r.Transform == nil:
	case *r.Transform == Transform{}:
		errs = append(errs, errors.New("transform has no expression"))
	case r.Transform.Tools != "" && r.MCP == nil:
		errs = append(errs, errors.New("transform.tools is for an MCP server"))
	}
	unseen := r.unseen(possible)
	if unseen == "" {
		if r.Unenforced {
			errs = append(errs, errors.New("unenforced has no effect: every request passes through a proxy"))
		}
		return errors.Join(errs...)
	}
	if len(own.requests) > 0 {
		errs = append(errs, fmt.Errorf("policy: %s decides on requests, but %s", quoted(own.requests), unseen))
	}
	if r.Transform.onRequests() {
		errs = append(errs, fmt.Errorf("transform changes requests, but %s", unseen))
	}
	var skipped []string
	if len(every.requests) > 0 {
		skipped = append(skipped, "spec.policy "+quoted(every.requests))
	}
	if spec.Transform.onRequests() {
		skipped = append(skipped, "spec.transform")
	}
	switch {
	case len(skipped) > 0 && !r.Unenforced:
		errs = append(errs, fmt.Errorf("%s cannot reach its requests, since %s: use only proxies, or accept it with unenforced: true", strings.Join(skipped, " and "), unseen))
	case len(skipped) == 0 && r.Unenforced:
		errs = append(errs, errors.New("unenforced has no effect: there are no rules on requests for every role"))
	}
	return errors.Join(errs...)
}

// Longest is how long a grant of the role can last.
func (r *Role) Longest() time.Duration {
	if limit := r.Duration(); limit != 0 {
		return limit
	}
	return longest
}

// Gives reports whether the role can be had in a way.
func (r *Role) Gives(access credential.Access) bool { return slices.Contains(r.Access, access) }

// unseen is why telltale does not see every request made with the role, or
// empty when it does.
func (r *Role) unseen(possible []credential.Access) string {
	if len(possible) == 0 {
		return "it raises the person's own account"
	}
	for _, access := range r.Access {
		if !access.Proxied() {
			return "access " + string(access) + " gives the credential away"
		}
	}
	return ""
}

func join(access []credential.Access) string {
	names := make([]string, 0, len(access))
	for _, one := range access {
		names = append(names, string(one))
	}
	return strings.Join(names, ", ")
}

func quoted(ids []string) string {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		names = append(names, fmt.Sprintf("@id %q", id))
	}
	return strings.Join(names, ", ")
}
