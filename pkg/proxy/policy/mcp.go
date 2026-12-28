package policy

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
)

// MCP is an MCP server that a gateway answers for at /<policy name>/mcp for as
// long as the policy is there.
type MCP struct {
	// URL is the server's Streamable HTTP endpoint.
	URL string `json:"url" clicky:"required,title=URL,desc=The server's https address on the public internet"`
	// Credential names what the gateway authenticates with. The gateway knows
	// where each may be sent, so a policy cannot take one elsewhere. Empty for
	// a server that needs none.
	Credential string `json:"credential,omitempty" clicky:"title=Credential,desc=Name of the gateway's credential for this server; empty when it needs none"`
}

// The name of an MCP server is part of its address and of its actions' names.
var mcpName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

// ValidMCPName reports whether an MCP server can have this name.
func ValidMCPName(name string) bool { return mcpName.MatchString(name) }

// validateMCP is the static check of a policy with an MCP server, which is
// decided by its Cedar alone.
func (p *EgressPolicy) validateMCP() error {
	var errs []error
	if !ValidMCPName(p.Name) {
		errs = append(errs, fmt.Errorf("metadata.name %q names an MCP server: use lowercase letters, digits and hyphens", p.Name))
	}
	if slices.Contains(endpoint.Groups, p.Name) {
		errs = append(errs, fmt.Errorf("metadata.name %q is a group of actions of every server: use another name", p.Name))
	}
	if err := PublicAddress(p.Spec.MCP.URL); err != nil {
		errs = append(errs, fmt.Errorf("spec.mcp.url: %w", err))
	}
	if len(p.Spec.Endpoints) > 0 || p.Spec.DefinitionRef != "" {
		errs = append(errs, errors.New("spec.mcp is a server of its own: leave out endpoints and definitionRef"))
	}
	if p.Spec.Transform != nil && *p.Spec.Transform == (Transform{}) {
		errs = append(errs, errors.New("spec.transform has neither tools, request nor response"))
	}
	if _, err := p.CedarPolicies(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// CedarPolicies are the rules in spec.policy.
func (p *EgressPolicy) CedarPolicies() (*cedar.Policies, error) {
	policies, err := cedar.Load("spec.policy", []byte(p.Spec.Policy))
	if err != nil {
		return nil, fmt.Errorf("spec.policy: %w", err)
	}
	return policies, nil
}

// IsService is whether a host is written as a service of a Kubernetes cluster:
// <service>.<namespace>.svc, with cluster.local after it or not.
func IsService(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	labels := strings.Split(strings.TrimSuffix(host, ".cluster.local"), ".")
	return len(labels) == 3 && labels[2] == "svc" && !slices.ContainsFunc(labels, func(label string) bool { return len(validation.IsDNS1123Label(label)) > 0 })
}

// UpstreamAddress refuses an address that is neither public nor that of a service in
// the gateway's cluster. A service may be without TLS, as most are.
func UpstreamAddress(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || !IsService(u.Hostname()) {
		return PublicAddress(raw)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.Fragment != "" {
		return errors.New("the address of a service must be plain, with http or https")
	}
	if host := strings.TrimSuffix(strings.ToLower(u.Hostname()), "."); strings.HasPrefix(host, "kubernetes.default.svc") {
		return errors.New("the API server of the cluster is not a service that a role can open")
	}
	return nil
}

// PublicAddress refuses an address that is not https on the public internet as
// far as its name tells. What a name resolves to is for who connects to check.
func PublicAddress(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return errors.New("it must be a plain https address")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if _, err := netip.ParseAddr(host); err == nil {
		return errors.New("name the server's host: an IP address is not accepted")
	}
	labels := strings.Split(host, ".")
	last := labels[len(labels)-1]
	switch {
	case len(labels) < 2, last == "", last[0] >= '0' && last[0] <= '9':
		return fmt.Errorf("%q is not a host on the public internet", host)
	case last == "local", last == "localhost", last == "internal", last == "arpa", last == "svc":
		return fmt.Errorf("%q is not a host on the public internet", host)
	}
	return nil
}
