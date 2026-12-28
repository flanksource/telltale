// Package http opens any other API that takes its credential in a header, through
// a gateway that holds it.
package http

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// Type is its name in Cedar actions and credentials.
const Type = "http"

type Role struct {
	Credential string   `json:"credential" clicky:"required,title=Credential,desc=Name of the credential in the gateway"`
	URL        string   `json:"url" clicky:"required,title=URL,desc=The API's https address on the public internet, or that of a service in the gateway's cluster such as http://orders.shop.svc:8080"`
	Methods    []string `json:"methods" clicky:"required,title=Methods,desc=HTTP methods such as GET"`
	Paths      []string `json:"paths" clicky:"required,title=Paths,desc=Paths under the address; * is within one part and ** any number of them"`
}

var methods = []string{"GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH", "DELETE"}

func (r *Role) Validate() error {
	errs := []error{
		credential.Blank("credential", r.Credential),
		credential.List{Field: "methods", Values: r.Methods, Valid: func(method string) bool { return slices.Contains(methods, method) }, Want: "one of " + strings.Join(methods, ", ")}.Check(),
		credential.List{Field: "paths", Values: r.Paths, Valid: func(at string) bool { return strings.HasPrefix(at, "/") && credential.Glob(at) }, Want: "a path that starts with /"}.Check(),
	}
	if err := policy.UpstreamAddress(r.URL); err != nil {
		errs = append(errs, fmt.Errorf("url: %w", err))
	}
	return errors.Join(errs...)
}

func (r *Role) Supports() credential.Support {
	return credential.Support{Access: credential.GatewayOnly()}
}

func (r *Role) Upstream() credential.Upstream {
	upstream := credential.Upstream{Engine: credential.HTTP, Address: r.URL, Credential: r.Credential, Targets: r.Paths}
	for _, method := range r.Methods {
		upstream.Actions = append(upstream.Actions, Type+":"+method)
	}
	return upstream
}

// Installer gives a command the address of each API, and its token.
func Installer() credential.Installer { return credential.Named{} }
