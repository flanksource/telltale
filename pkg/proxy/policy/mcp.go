package policy

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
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

// Transform changes what passes between callers and an MCP server. Each is a CEL
// expression with gomplate's functions, whose value takes the place of what it
// was given. One that fails lets nothing pass.
type Transform struct {
	// Tools changes the list of tools, as the variable tools.
	Tools string `json:"tools,omitempty" clicky:"title=Tools,desc=The list of tools that callers get; given tools, caller and server"`
	// Request changes the params of every other request. Policies decide on
	// what it makes of them, which is what is sent.
	Request string `json:"request,omitempty" clicky:"title=Request,desc=The params sent to the server; given method, params, caller and server"`
	// Response changes the result of every other request.
	Response string `json:"response,omitempty" clicky:"title=Response,desc=The result that callers get; given result, method, params, caller and server"`
}

// The variables that each transform has.
var (
	ToolsVariables    = []string{"tools", "caller", "server"}
	RequestVariables  = []string{"method", "params", "caller", "server"}
	ResponseVariables = []string{"result", "method", "params", "caller", "server"}
)

// Check has check compile each expression there is, with its variables.
func (t *Transform) Check(check func(expression string, variables []string) error) error {
	if t == nil {
		return nil
	}
	var errs []error
	for _, each := range []struct {
		name, expression string
		variables        []string
	}{{"tools", t.Tools, ToolsVariables}, {"request", t.Request, RequestVariables}, {"response", t.Response, ResponseVariables}} {
		if each.expression == "" {
			continue
		}
		if err := check(each.expression, each.variables); err != nil {
			errs = append(errs, fmt.Errorf("spec.transform.%s: %w", each.name, err))
		}
	}
	return errors.Join(errs...)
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
	if err := publicAddress(p.Spec.MCP.URL); err != nil {
		errs = append(errs, fmt.Errorf("spec.mcp.url: %w", err))
	}
	if len(p.Spec.Principals) > 0 || len(p.Spec.Rules) > 0 || p.Spec.DefinitionRef != "" {
		errs = append(errs, errors.New("spec.mcp is decided by spec.policy alone: leave out principals, rules and definitionRef"))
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

// publicAddress refuses an address that is not https on the public internet as
// far as its name tells. What a name resolves to is for who connects to check.
func publicAddress(raw string) error {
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
	case last == "local", last == "localhost", last == "internal", last == "arpa":
		return fmt.Errorf("%q is not a host on the public internet", host)
	}
	return nil
}
