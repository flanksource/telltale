package policy

import (
	"errors"
	"fmt"
)

// Transform changes what passes between callers and a server. Each is a CEL
// expression with gomplate's functions, whose value takes the place of what it
// was given. One that fails lets nothing pass.
//
// An MCP server's change a message's params and result, and any other's a whole
// HTTP request and response: see MCPVariables and HTTPVariables.
type Transform struct {
	// Tools changes the list of tools of an MCP server, as the variable tools.
	Tools string `json:"tools,omitempty" clicky:"title=Tools,desc=For an MCP server only: the list of tools that callers get"`
	// Request changes a request before anything is decided on it. Policies
	// decide on what it makes, which is what is sent. For an MCP server, it
	// changes the params of every request but the list of tools.
	Request string `json:"request,omitempty" clicky:"title=Request,desc=The request to send. For an MCP server: its params"`
	// Response changes the answer to a request.
	Response string `json:"response,omitempty" clicky:"title=Response,desc=The response that callers get. For an MCP server: its result"`
}

// TransformVariables are what each expression of a Transform is given. One that
// is nil cannot be used.
type TransformVariables struct{ Tools, Request, Response []string }

var (
	// MCPVariables are for an MCP server.
	MCPVariables = TransformVariables{
		Tools:    []string{"tools", "caller", "server"},
		Request:  []string{"method", "params", "caller", "server"},
		Response: []string{"result", "method", "params", "caller", "server"},
	}
	// HTTPVariables are for every other HTTP server.
	HTTPVariables = TransformVariables{
		Request:  []string{"request", "caller", "endpoint"},
		Response: []string{"response", "request", "caller", "endpoint"},
	}
)

// CheckTransform has check compile each expression of the policy's transform,
// with the variables it is given.
func (p *EgressPolicy) CheckTransform(check func(expression string, variables []string) error) error {
	variables := HTTPVariables
	if p.Spec.MCP != nil {
		variables = MCPVariables
	}
	return p.Spec.Transform.Check(variables, check)
}

// Check has check compile each expression there is, with its variables.
func (t *Transform) Check(given TransformVariables, check func(expression string, variables []string) error) error {
	if t == nil {
		return nil
	}
	var errs []error
	for _, each := range []struct {
		name, expression string
		variables        []string
	}{{"tools", t.Tools, given.Tools}, {"request", t.Request, given.Request}, {"response", t.Response, given.Response}} {
		if each.expression == "" || each.variables == nil {
			continue
		}
		if err := check(each.expression, each.variables); err != nil {
			errs = append(errs, fmt.Errorf("transform.%s: %w", each.name, err))
		}
	}
	return errors.Join(errs...)
}

// validateHTTP is the static check of a transform for a server other than an
// MCP one.
func (t *Transform) validateHTTP() error {
	if t == nil {
		return nil
	}
	if t.Tools != "" {
		return errors.New("transform.tools is for an MCP server: it needs spec.mcp")
	}
	return (&HTTPTransform{t.Request, t.Response}).Validate()
}

// HTTPTransform is a Transform of requests to servers other than MCP ones.
type HTTPTransform struct {
	Request  string `json:"request,omitempty" clicky:"title=Request,desc=CEL expression whose value is the request to send. It has request and caller"`
	Response string `json:"response,omitempty" clicky:"title=Response,desc=CEL expression whose value is the response to give. It has response and request and caller"`
}

// Validate is the static check of a transform. It compiles nothing.
func (t *HTTPTransform) Validate() error {
	if t != nil && *t == (HTTPTransform{}) {
		return errors.New("transform has neither request nor response")
	}
	return nil
}

// Check has check compile each expression there is, with its variables.
func (t *HTTPTransform) Check(check func(expression string, variables []string) error) error {
	if t == nil {
		return nil
	}
	return (&Transform{Request: t.Request, Response: t.Response}).Check(HTTPVariables, check)
}
