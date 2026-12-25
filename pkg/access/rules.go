package access

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// The actions of a grant, which Cedar decides for every role. All others are of
// requests, which it decides for those used through a proxy.
const (
	ActionRequest = "access:request"
	ActionApprove = "access:approve"
	ActionRedeem  = "access:redeem"
	ActionRenew   = "access:renew"
)

var (
	grantActions = []string{ActionRequest, ActionApprove, ActionRedeem, ActionRenew}
	// requestGroups cut across targets: each action of a request is in one.
	requestGroups = []string{"read", "write", "delete", "call"}
)

// Transform changes grants, and what passes through a proxy. Each is a CEL
// expression with gomplate's functions, whose value takes the place of what it
// was given. One that fails lets nothing pass.
type Transform struct {
	// Grant changes what somebody asks for, before anything is decided on it.
	Grant string `json:"grant,omitempty" clicky:"title=Grant,desc=The grant to decide on; it can be made shorter or narrower and never exceeds the role"`
	// Tools, Request and Response are those of an EgressPolicy.
	Tools    string `json:"tools,omitempty" clicky:"title=Tools,desc=For an MCP server only: the list of tools that callers get"`
	Request  string `json:"request,omitempty" clicky:"title=Request,desc=The request to send through a proxy. For a role on an MCP server: its params"`
	Response string `json:"response,omitempty" clicky:"title=Response,desc=The response that callers get through a proxy. For a role on an MCP server: its result"`
}

var grantVariables = []string{"grant", "caller", "role"}

// onRequests reports whether a transform has to see requests.
func (t *Transform) onRequests() bool {
	return t != nil && (t.Tools != "" || t.Request != "" || t.Response != "")
}

// check has compile check each expression there is, with its variables. Those
// for requests are what an EgressPolicy's have, and the role.
func (t *Transform) check(given policy.TransformVariables, compile func(expression string, variables []string) error) error {
	if t == nil {
		return nil
	}
	var errs []error
	if t.Grant != "" {
		if err := compile(t.Grant, grantVariables); err != nil {
			errs = append(errs, fmt.Errorf("transform.grant: %w", err))
		}
	}
	and := func(variables []string) []string {
		if variables == nil {
			return nil
		}
		return append(slices.Clone(variables), "role")
	}
	shared := policy.Transform{Tools: t.Tools, Request: t.Request, Response: t.Response}
	return errors.Join(append(errs, shared.Check(policy.TransformVariables{Tools: and(given.Tools), Request: and(given.Request), Response: and(given.Response)}, compile))...)
}

// CheckTransforms has compile check every CEL expression of the policy. For all
// roles together, a request is an HTTP one, whatever the target. A role on an
// MCP server has its messages.
func (p *AccessPolicy) CheckTransforms(compile func(expression string, variables []string) error) error {
	every := policy.HTTPVariables
	every.Tools = policy.MCPVariables.Tools
	var errs []error
	if err := p.Spec.Transform.check(every, compile); err != nil {
		errs = append(errs, fmt.Errorf("spec.%w", err))
	}
	for i := range p.Spec.Roles {
		role := &p.Spec.Roles[i]
		variables := policy.HTTPVariables
		if role.MCP != nil {
			variables = policy.MCPVariables
		}
		if err := role.Transform.check(variables, compile); err != nil {
			errs = append(errs, fmt.Errorf("role %s: %w", role.Name, err))
		}
	}
	return errors.Join(errs...)
}

// rules are Cedar policies and what they are about.
type rules struct {
	policies *cedar.Policies
	// requests are the ids of the rules on requests, and not only on grants.
	requests []string
	// permitsGrants is whether a rule permits an action of a grant, so that
	// what no rule permits is refused.
	permitsGrants bool
}

// load reads a Cedar document. Its actions must be ones that exist: a mistyped
// forbid would otherwise forbid nothing. only is the kind of target it is for,
// or empty for every one.
func load(document, only string) (rules, error) {
	if strings.TrimSpace(document) == "" {
		return rules{}, nil
	}
	policies, err := cedar.Load("policy", []byte(document))
	if err != nil {
		return rules{}, err
	}
	return describe(policies, only)
}

// describe finds what policies are about.
func describe(policies *cedar.Policies, only string) (rules, error) {
	scopes, err := policies.Scopes()
	if err != nil {
		return rules{}, err
	}
	found := rules{policies: policies}
	for _, scope := range scopes {
		grants, requests := scope.Every, scope.Every
		for _, action := range scope.Actions {
			if err := knownAction(action, only); err != nil {
				return rules{}, fmt.Errorf("@id %q: %w", scope.ID, err)
			}
			if slices.Contains(grantActions, action) {
				grants = true
			} else {
				requests = true
			}
		}
		if requests {
			found.requests = append(found.requests, scope.ID)
		}
		found.permitsGrants = found.permitsGrants || scope.Permit && grants
	}
	return found, nil
}

func knownAction(action, only string) error {
	if slices.Contains(grantActions, action) || slices.Contains(requestGroups, action) {
		return nil
	}
	prefix, rest, named := strings.Cut(action, ":")
	if !named || rest == "" || !slices.ContainsFunc(kinds, func(kind kind) bool { return kind.name == prefix }) {
		return fmt.Errorf("there is no action %q: use one of %s, or a target's own, such as github:pulls/create", action, strings.Join(slices.Concat(grantActions, requestGroups), ", "))
	}
	if only != "" && prefix != only {
		return fmt.Errorf("action %q never happens in a role on %s", action, only)
	}
	return nil
}

func isJSON(field, value string) error {
	if value != "" && !json.Valid([]byte(value)) {
		return fmt.Errorf("%s is not JSON", field)
	}
	return nil
}

func isHTTPS(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "https" && u.Host != ""
}
