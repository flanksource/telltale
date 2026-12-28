// Package policy implements the EgressPolicy custom resource: Cedar policies
// that say what verified callers may do through a proxy's endpoints, or through
// an MCP server that it opens, and CEL transforms of what passes.
package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/proxy/principal"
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

// EgressPolicy says who may do what through named proxy endpoints of a
// TraceDefinition, or through an MCP server.
type EgressPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              Spec `json:"spec"`
}

// Spec is what Policy decides on: named endpoints, or an MCP server.
type Spec struct {
	Description string `json:"description,omitempty" clicky:"title=Description,desc=What the policy is for"`
	// DefinitionRef names the TraceDefinition this policy applies to; empty
	// matches whichever definition loads it explicitly (such as a sibling
	// document in the same YAML file or --policy).
	DefinitionRef string `json:"definitionRef,omitempty" clicky:"title=Definition reference,desc=Name of the TraceDefinition whose endpoints this policy authorizes"`
	// Endpoints are those that Policy and Transform are for. No other request is
	// decided or changed by them.
	Endpoints []string `json:"endpoints,omitempty" clicky:"title=Endpoints,desc=Named proxy endpoints this policy is for; required without mcp"`
	// MCP is a server that an MCP gateway opens, in place of endpoints. Adding
	// the policy adds the server.
	MCP *MCP `json:"mcp,omitempty" clicky:"title=MCP server,desc=An MCP server the gateway answers for under the policy's name"`
	// Policy are the Cedar rules. What none permits is refused, and a forbid of
	// any policy wins. Each tool of an MCP server is an action,
	// Action::"<name>/<tool>", in the group Action::"<name>".
	Policy string `json:"policy" clicky:"required,title=Policy,desc=Cedar policies that say who may do what through the endpoints or with the MCP server"`
	// Transform changes what passes between callers and the MCP server or the
	// endpoints, for every caller.
	Transform *Transform `json:"transform,omitempty" clicky:"title=Transform,desc=CEL expressions that change what passes between callers and the MCP server or the endpoints"`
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
	if err := p.Spec.Transform.validateHTTP(); err != nil {
		errs = append(errs, fmt.Errorf("spec.%w", err))
	}
	if len(p.Spec.Endpoints) == 0 {
		errs = append(errs, errors.New("spec.endpoints is required: name at least one endpoint"))
	}
	for i, name := range p.Spec.Endpoints {
		if strings.TrimSpace(name) == "" || slices.Contains(p.Spec.Endpoints[:i], name) {
			errs = append(errs, fmt.Errorf("spec.endpoints[%d]: %q is blank or named twice", i, name))
		}
	}
	if _, err := p.CedarPolicies(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// AppliesToDefinition reports whether p targets defName.
func (p *EgressPolicy) AppliesToDefinition(defName string) bool {
	return p.Spec.DefinitionRef == "" || p.Spec.DefinitionRef == defName
}

// ValidateAgainst checks that the target TraceDefinition has every endpoint of
// p, and the provider of every caller that its rules name.
func (p *EgressPolicy) ValidateAgainst(providers map[string]struct{}, endpoints map[string]struct{}) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if p.Spec.MCP != nil {
		return errors.New("spec.mcp is for an MCP gateway: a TraceDefinition has no use for it")
	}
	var errs []error
	for i, name := range p.Spec.Endpoints {
		if _, ok := endpoints[name]; !ok {
			errs = append(errs, fmt.Errorf("spec.endpoints[%d]: no proxy with auth.mode oidc declares endpoint %q", i, name))
		}
	}
	policies, err := p.CedarPolicies()
	if err != nil {
		return err
	}
	named, err := policies.Entities()
	if err != nil {
		return fmt.Errorf("spec.policy: %w", err)
	}
	for _, uid := range named {
		if uid.Type != principal.User && uid.Type != principal.Workload {
			continue
		}
		escaped, _, _ := strings.Cut(string(uid.ID), "/")
		provider, err := url.PathUnescape(escaped)
		if _, ok := providers[provider]; !ok || err != nil {
			errs = append(errs, fmt.Errorf("spec.policy: %s: provider %q is not in any spec.proxy.http[].auth.oidc", uid, provider))
		}
	}
	return errors.Join(errs...)
}
