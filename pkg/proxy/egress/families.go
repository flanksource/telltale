// Package egress is the http-family credential dispatcher an HTTP proxy
// enforces: each endpoint routes requests to a connection, which
// authenticates them upstream. A client holds only the endpoint's
// placeholder; a placeholder anywhere but the endpoint's credential header,
// or sent to another endpoint, is rejected as exfiltration, never stripped.
package egress

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

// family is what telltale knows of one connection type: the header its
// credential travels in and how a request decodes to an access.
type family struct {
	// target is the bare target an action names to cover every target.
	target     string
	header     string
	defaultURL string
	verbs      []string
	// operations are the operation names a rule may use as its verb, beside
	// verbs.
	operations []string
	// caseless targets are compared lowercased, as the upstream treats them.
	caseless bool
	// scheme prefixes the credential when the dispatcher sets the header
	// itself; http connections set it through their own transport.
	scheme string
	access func(r *http.Request, rel string, body []byte) (target, verb, operation string)
	// judged families are authorized by their connection's own rules, over
	// more than a target and a verb, and not by EgressPolicies.
	judged bool
}

// families are keyed by commons-db's connection types, named here so that this
// package needs no database.
var families = map[string]*family{
	"http": {
		target: "http", header: "Authorization",
		verbs: []string{"read", "write", "GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH", "DELETE"},
		access: func(r *http.Request, rel string, _ []byte) (string, string, string) {
			return rel, methodVerb(r.Method), r.Method
		},
	},
	"github": {
		target: "github", header: "Authorization", scheme: "Bearer",
		defaultURL: "https://api.github.com",
		verbs:      []string{"read", "write"}, operations: githubOperationIDs(), caseless: true, access: githubAccess,
	},
	"anthropic": {
		target: "ai", header: "X-Api-Key",
		defaultURL: "https://api.anthropic.com",
		verbs:      []string{"read", "write", "call"}, access: aiAccess,
	},
	"openai": {
		target: "ai", header: "Authorization", scheme: "Bearer",
		defaultURL: "https://api.openai.com",
		verbs:      []string{"read", "write", "call"}, access: aiAccess,
	},
	"cloudflare": {
		target: "cloudflare", header: "Authorization", scheme: "Bearer",
		defaultURL: "https://api.cloudflare.com", judged: true,
		access: func(r *http.Request, _ string, _ []byte) (string, string, string) {
			return "cloudflare", methodVerb(r.Method), ""
		},
	},
}

// Types are the connection types an http proxy endpoint can route to.
func Types() []string {
	var types []string
	for name := range families {
		types = append(types, name)
	}
	slices.Sort(types)
	return types
}

// Credential is the header a connection type's credential travels in, and the
// scheme before it.
func Credential(connectionType string) (header, scheme string) {
	f := families[connectionType]
	return f.header, f.scheme
}

func methodVerb(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return "read"
	}
	return "write"
}

// githubAccess decodes a REST route to its repository (owner/repo), user,
// gist or org:<owner> and, when the operation table has it, its operation;
// a GraphQL document to a read or a write by its operation type, never by the
// client-chosen operationName. Segments are unescaped and lowercased as
// GitHub resolves them, so FlankSource or flanksourc%65 is flanksource.
func githubAccess(r *http.Request, rel string, body []byte) (string, string, string) {
	if rel == "/graphql" {
		var request struct {
			Query string `json:"query"`
		}
		verb := "write"
		if json.Unmarshal(body, &request) == nil && graphqlQuery(request.Query) {
			verb = "read"
		}
		return "graphql", verb, ""
	}
	parts := strings.Split(strings.TrimPrefix(rel, "/"), "/")
	for i, part := range parts {
		if unescaped, err := url.PathUnescape(part); err == nil {
			part = unescaped
		}
		parts[i] = strings.ToLower(part)
	}
	target := "github"
	switch {
	case len(parts) >= 3 && parts[0] == "repos":
		target = parts[1] + "/" + parts[2]
	case parts[0] == "user":
		target = "user"
	case parts[0] == "gists":
		target = "gist"
	case len(parts) >= 2 && parts[0] == "orgs":
		target = "org:" + parts[1]
	}
	return target, methodVerb(r.Method), githubOperationID(r.Method, parts)
}

// graphqlQuery reports whether document parses cleanly and defines only
// query operations (plus any fragments), rejecting mutations, subscriptions,
// empty documents, and syntax errors.
func graphqlQuery(document string) bool {
	doc, err := parser.ParseQuery(&ast.Source{Input: document})
	if err != nil || len(doc.Operations) == 0 {
		return false
	}
	for _, op := range doc.Operations {
		if op.Operation != ast.Query {
			return false
		}
	}
	return true
}

// aiAccess decodes a request to the model its body names: inference is a
// call, a listing a read.
func aiAccess(r *http.Request, _ string, body []byte) (string, string, string) {
	var request struct {
		Model string `json:"model"`
	}
	target := "ai"
	if json.Unmarshal(body, &request) == nil && request.Model != "" {
		target = "model/" + request.Model
	}
	verb := methodVerb(r.Method)
	if r.Method == http.MethodPost {
		verb = "call"
	}
	return target, verb, ""
}

// globMatch matches target against pattern segment by segment: * and other
// path.Match globs within one segment, ** across any number of them.
func globMatch(pattern, target string) bool {
	return segmentsMatch(strings.Split(strings.Trim(pattern, "/"), "/"), strings.Split(strings.Trim(target, "/"), "/"))
}

func segmentsMatch(pattern, target []string) bool {
	if len(pattern) == 0 {
		return len(target) == 0
	}
	if pattern[0] == "**" {
		for i := 0; i <= len(target); i++ {
			if segmentsMatch(pattern[1:], target[i:]) {
				return true
			}
		}
		return false
	}
	if len(target) == 0 {
		return false
	}
	ok, err := path.Match(pattern[0], target[0])
	return err == nil && ok && segmentsMatch(pattern[1:], target[1:])
}

// targetMatch matches a rule or match target against a decoded one.
func (f *family) targetMatch(pattern, target string) bool {
	if f.caseless {
		pattern = strings.ToLower(pattern)
		target = strings.ToLower(target)
	}
	return globMatch(pattern, target)
}

// validAction is what an endpoint refuses of an action at load: a verb its
// connection type does not know.
func validAction(f *family, verb string) error {
	if verb == "*" || slices.Contains(f.verbs, verb) || f.namesOperation(verb) {
		return nil
	}
	if len(f.operations) > 0 {
		return fmt.Errorf("verb %q is not one of %s, nor an operation telltale knows", verb, strings.Join(append([]string{"*"}, f.verbs...), ", "))
	}
	return fmt.Errorf("verb %q is not one of %s", verb, strings.Join(append([]string{"*"}, f.verbs...), ", "))
}
