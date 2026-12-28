// Package mcp opens tools of an MCP server through a gateway.
package mcp

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// Type is its name in Cedar actions and credentials.
const Type = "mcp"

// Role are tools of an MCP server.
type Role struct {
	URL        string   `json:"url" clicky:"required,title=URL,desc=The server's https address on the public internet, or that of a service in the gateway's cluster such as http://orders.shop.svc:8080"`
	Credential string   `json:"credential,omitempty" clicky:"title=Credential,desc=Name of the gateway's credential for this server; empty when it needs none"`
	Tools      []string `json:"tools" clicky:"required,title=Tools,desc=Tools by name; * is all and those added later"`
}

func (r *Role) Validate() error {
	errs := []error{credential.List{Field: "tools", Values: r.Tools, Valid: func(tool string) bool { return strings.TrimSpace(tool) != "" }, Want: "the name of a tool"}.Check()}
	if err := policy.UpstreamAddress(r.URL); err != nil {
		errs = append(errs, fmt.Errorf("url: %w", err))
	}
	return errors.Join(errs...)
}

func (r *Role) Supports() credential.Support {
	return credential.Support{Access: credential.GatewayOnly()}
}

func (r *Role) Upstream() credential.Upstream {
	upstream := credential.Upstream{Engine: credential.MCP, Address: r.URL, Credential: r.Credential}
	if slices.Contains(r.Tools, "*") {
		return upstream
	}
	for _, tool := range r.Tools {
		upstream.Actions = append(upstream.Actions, Type+":"+tool)
	}
	return upstream
}

// Installer gives a command the address of each server, and its token.
func Installer() credential.Installer { return credential.Named{Path: "/mcp"} }
