// Package policy implements the EgressPolicy custom resource: authorization
// binding verified caller principals to proxy endpoints with Cedar-style
// permit/forbid rules (default deny, forbid overrides permit), and, for an MCP
// server, the server itself with its rules in Cedar.
package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// The resource's group, version and kind, beside TraceDefinition and Deployer.
const (
	Group      = "telltale.flanksource.com"
	Version    = "v1alpha1"
	APIVersion = Group + "/" + Version
	Kind       = "EgressPolicy"
	Plural     = "egresspolicies"
	CRDFile    = "crds/" + Group + "_" + Plural + ".yaml"
)

// EgressPolicy grants or forbids specific principals access to actions on
// named proxy endpoints of a TraceDefinition.
type EgressPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              Spec `json:"spec"`
}

// Spec binds Principals to Rules over named endpoints, or opens an MCP server
// to whom Cedar permits.
type Spec struct {
	Description string `json:"description,omitempty" clicky:"title=Description"`
	// DefinitionRef names the TraceDefinition this policy applies to; empty
	// matches whichever definition loads it explicitly (such as a sibling
	// document in the same YAML file or --policy).
	DefinitionRef string      `json:"definitionRef,omitempty" clicky:"title=Definition reference,desc=Name of the TraceDefinition whose endpoints this policy authorizes"`
	Principals    []Principal `json:"principals,omitempty" clicky:"title=Principals,desc=Callers this policy applies to (OR across entries; AND within an entry); required without mcp"`
	Rules         []Rule      `json:"rules,omitempty" clicky:"title=Rules,desc=Permit and forbid rules over named endpoints (default deny; forbid wins); required without mcp"`
	// MCP is a server that an MCP gateway opens, in place of principals and
	// rules. Adding the policy adds the server.
	MCP *MCP `json:"mcp,omitempty" clicky:"title=MCP server,desc=An MCP server the gateway answers for under the policy's name"`
	// Policy are the Cedar rules of the MCP server. Each of its tools is an
	// action, Action::"<name>/<tool>", in the group Action::"<name>".
	Policy string `json:"policy,omitempty" clicky:"title=Policy,desc=Cedar policies that say who may use the MCP server and which of its tools"`
	// Transform changes what passes between callers and the MCP server, or
	// between the principals and the endpoints that the rules name.
	Transform *Transform `json:"transform,omitempty" clicky:"title=Transform,desc=CEL expressions that change what passes between these callers and the MCP server or the rules' endpoints"`
}

// Principal matches a verified caller. All non-empty fields inside one
// Principal must match (AND); a policy matches when any Principal matches (OR).
type Principal struct {
	// Provider names an auth.oidc entry (by its name, or issuer when unnamed).
	Provider string `json:"provider,omitempty" clicky:"title=Provider,desc=OIDC provider name or issuer from spec.proxy.http[].auth.oidc"`
	// Subject matches the caller's subject (exact or path.Match glob).
	Subject string `json:"subject,omitempty" clicky:"title=Subject,desc=Subject exact value or glob"`
	// Claims requires each named JWT claim to match its glob value.
	Claims map[string]string `json:"claims,omitempty" clicky:"title=Claims,desc=JWT claim values (exact or glob) the caller's token must carry"`
	// AnyAuthenticated explicitly matches any caller verified by auth.oidc.
	AnyAuthenticated bool `json:"anyAuthenticated,omitempty" clicky:"title=Any authenticated,desc=Explicitly match any caller authenticated by auth.oidc"`
}

// Rule permits or forbids <target>:<verb> actions on one or more endpoints.
type Rule struct {
	Name      string          `json:"name,omitempty" clicky:"title=Name,desc=Optional rule name recorded on decisions; defaults to <policy>#<index>"`
	Endpoints []string        `json:"endpoints" clicky:"required,title=Endpoints,desc=Named proxy endpoints this rule applies to"`
	Effect    endpoint.Effect `json:"effect,omitempty" clicky:"title=Effect,desc=permit (default) or forbid"`
	Actions   []string        `json:"actions" clicky:"required,title=Actions,desc=<target>:<verb> actions in each endpoint connection type's grammar"`
}

// Decode reads one EgressPolicy from YAML or JSON, refusing unknown fields.
func Decode(data []byte) (*EgressPolicy, error) {
	raw, err := yaml.YAMLToJSON(data)
	if err != nil {
		return nil, fmt.Errorf("decode egress policy: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var pol EgressPolicy
	if err := decoder.Decode(&pol); err != nil {
		return nil, fmt.Errorf("decode egress policy: %w", err)
	}
	if pol.APIVersion != APIVersion || pol.Kind != Kind {
		return nil, fmt.Errorf("decode egress policy: want apiVersion %s and kind %s, got %q and %q", APIVersion, Kind, pol.APIVersion, pol.Kind)
	}
	return &pol, nil
}

// Validate checks static policy syntax without requiring a TraceDefinition.
func (p *EgressPolicy) Validate() error {
	var errs []error
	if strings.TrimSpace(p.Name) == "" {
		errs = append(errs, errors.New("metadata.name is required"))
	}
	if p.Spec.MCP != nil {
		return errors.Join(append(errs, p.validateMCP())...)
	}
	if p.Spec.Policy != "" {
		errs = append(errs, errors.New("spec.policy is for an MCP server: it needs spec.mcp"))
	}
	if err := p.Spec.Transform.validateHTTP(); err != nil {
		errs = append(errs, fmt.Errorf("spec.%w", err))
	}
	if len(p.Spec.Principals) == 0 {
		errs = append(errs, errors.New("spec.principals is required: name at least one principal matcher"))
	}
	for i, principal := range p.Spec.Principals {
		if err := principal.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("spec.principals[%d]: %w", i, err))
		}
	}
	if len(p.Spec.Rules) == 0 {
		errs = append(errs, errors.New("spec.rules is required: name at least one rule"))
	}
	names := map[string]bool{}
	for i, rule := range p.Spec.Rules {
		if err := rule.validate(names); err != nil {
			errs = append(errs, fmt.Errorf("spec.rules[%d]: %w", i, err))
		}
	}
	return errors.Join(errs...)
}

// Validate is the static check of a matcher.
func (p Principal) Validate() error {
	var errs []error
	if p.Provider == "" && p.Subject == "" && len(p.Claims) == 0 && !p.AnyAuthenticated {
		return errors.New("principal must specify at least one selector (provider, subject, claims, or anyAuthenticated)")
	}
	if p.AnyAuthenticated && (p.Subject != "" || len(p.Claims) > 0) {
		errs = append(errs, errors.New("anyAuthenticated cannot be combined with subject or claims"))
	}
	if p.Subject != "" {
		errs = append(errs, validateGlob("subject", p.Subject))
	}
	for claim, pattern := range p.Claims {
		if strings.TrimSpace(claim) == "" {
			errs = append(errs, errors.New("claims key must not be blank"))
		}
		errs = append(errs, validateGlob("claims."+claim, pattern))
	}
	return errors.Join(errs...)
}

func (r Rule) validate(names map[string]bool) error {
	var errs []error
	if r.Name != "" {
		if names[r.Name] {
			errs = append(errs, fmt.Errorf("rule name %q is used twice", r.Name))
		}
		names[r.Name] = true
	}
	if r.Effect != "" && r.Effect != endpoint.Permit && r.Effect != endpoint.Forbid {
		errs = append(errs, fmt.Errorf("effect %q is not permit or forbid", r.Effect))
	}
	if len(r.Endpoints) == 0 {
		errs = append(errs, errors.New("endpoints is required"))
	}
	for _, ep := range r.Endpoints {
		if strings.TrimSpace(ep) == "" {
			errs = append(errs, errors.New("endpoint name must not be blank"))
		}
	}
	if len(r.Actions) == 0 {
		errs = append(errs, errors.New("actions is required"))
	}
	for _, action := range r.Actions {
		if _, _, ok := endpoint.SplitAction(action); !ok {
			errs = append(errs, fmt.Errorf("action %q is not <target>:<verb>", action))
		}
	}
	return errors.Join(errs...)
}

func validateGlob(field, pattern string) error {
	if strings.TrimSpace(pattern) == "" {
		return fmt.Errorf("%s must not be blank", field)
	}
	if _, err := path.Match(pattern, ""); err != nil {
		return fmt.Errorf("%s %q is not a valid glob: %w", field, pattern, err)
	}
	return nil
}

// AppliesToDefinition reports whether p targets defName.
func (p *EgressPolicy) AppliesToDefinition(defName string) bool {
	return p.Spec.DefinitionRef == "" || p.Spec.DefinitionRef == defName
}

// ValidateAgainst checks that every provider and endpoint referenced by p
// exists on the target TraceDefinition.
func (p *EgressPolicy) ValidateAgainst(providers map[string]struct{}, endpoints map[string]struct{}) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if p.Spec.MCP != nil {
		return errors.New("spec.mcp is for an MCP gateway: a TraceDefinition has no use for it")
	}
	var errs []error
	for i, principal := range p.Spec.Principals {
		if principal.Provider == "" {
			continue
		}
		if _, ok := providers[principal.Provider]; !ok {
			errs = append(errs, fmt.Errorf("spec.principals[%d].provider %q is not in any spec.proxy.http[].auth.oidc", i, principal.Provider))
		}
	}
	for i, rule := range p.Spec.Rules {
		for _, ep := range rule.Endpoints {
			if _, ok := endpoints[ep]; !ok {
				errs = append(errs, fmt.Errorf("spec.rules[%d].endpoints: no proxy with auth.mode oidc declares endpoint %q", i, ep))
			}
		}
	}
	return errors.Join(errs...)
}

// MatchesCaller reports whether caller satisfies at least one Principal in p.
func (p *EgressPolicy) MatchesCaller(caller *identity.Caller) bool {
	return slices.ContainsFunc(p.Spec.Principals, func(matcher Principal) bool {
		return matcher.Matches(caller)
	})
}

// Matches reports whether caller satisfies every field set on p.
func (p Principal) Matches(caller *identity.Caller) bool {
	if caller == nil {
		return false
	}
	if p.AnyAuthenticated {
		return p.Provider == "" || caller.Provider == p.Provider
	}
	if p.Provider != "" && caller.Provider != p.Provider {
		return false
	}
	if p.Subject != "" && !globMatch(p.Subject, caller.Subject) {
		return false
	}
	for claim, pattern := range p.Claims {
		if !claimMatches(caller.Claims, claim, pattern) {
			return false
		}
	}
	return true
}

// MatchesEndpoint reports whether rule applies to endpointName.
func (r Rule) MatchesEndpoint(endpointName string) bool {
	return slices.Contains(r.Endpoints, endpointName)
}

// RuleName returns the rule's explicit name or <policy>#<index>.
func (p *EgressPolicy) RuleName(index int) string {
	if name := p.Spec.Rules[index].Name; name != "" {
		return p.Name + "/" + name
	}
	return fmt.Sprintf("%s#%d", p.Name, index)
}

func claimMatches(claims map[string]any, key, pattern string) bool {
	if claims == nil {
		return false
	}
	val, ok := claims[key]
	if !ok {
		return false
	}
	switch typed := val.(type) {
	case string:
		return globMatch(pattern, typed)
	case []string:
		return slices.ContainsFunc(typed, func(item string) bool { return globMatch(pattern, item) })
	case []any:
		return slices.ContainsFunc(typed, func(item any) bool {
			s, ok := item.(string)
			return ok && globMatch(pattern, s)
		})
	default:
		return globMatch(pattern, fmt.Sprint(typed))
	}
}

func globMatch(pattern, value string) bool {
	ok, err := path.Match(pattern, value)
	return err == nil && ok
}
