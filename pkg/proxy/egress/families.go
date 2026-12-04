// Package egress is the http-family credential dispatcher an HTTP proxy
// enforces: each endpoint routes requests to a connection, which
// authenticates them upstream. A client holds only the endpoint's
// placeholder; a placeholder anywhere but the endpoint's credential header,
// or sent to another endpoint, is rejected as exfiltration, never stripped.
package egress

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/flanksource/commons-db/models"
)

// family is what telltale knows of one connection type: the header its
// credential travels in, how its placeholder looks, and how a request
// decodes to an access.
type family struct {
	// target is the bare target an action names to cover every target.
	target     string
	header     string
	prefix     string
	defaultURL string
	verbs      []string
	// operations are the operation names a rule may use as its verb, beside
	// verbs; a bare action (no target) must name one.
	operations []string
	// caseless targets are compared lowercased, as the upstream treats them.
	caseless bool
	// scheme prefixes the credential when the dispatcher sets the header
	// itself; http connections set it through their own transport.
	scheme string
	access func(r *http.Request, rel string, body []byte) (target, verb, operation string)
}

var families = map[string]*family{
	models.ConnectionTypeHTTP: {
		target: "http", header: "Authorization", prefix: "telltale_",
		verbs: []string{"read", "write", "GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH", "DELETE"},
		access: func(r *http.Request, rel string, _ []byte) (string, string, string) {
			return rel, methodVerb(r.Method), r.Method
		},
	},
	models.ConnectionTypeGithub: {
		target: "github", header: "Authorization", prefix: "ghp_", scheme: "Bearer",
		defaultURL: "https://api.github.com",
		verbs:      []string{"read", "write"}, operations: githubOperationIDs(), caseless: true, access: githubAccess,
	},
	models.ConnectionTypeAnthropic: {
		target: "ai", header: "X-Api-Key", prefix: "sk-ant-api03-",
		defaultURL: "https://api.anthropic.com",
		verbs:      []string{"read", "write", "call"}, access: aiAccess,
	},
	models.ConnectionTypeOpenAI: {
		target: "ai", header: "Authorization", prefix: "sk-", scheme: "Bearer",
		defaultURL: "https://api.openai.com",
		verbs:      []string{"read", "write", "call"}, access: aiAccess,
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

// placeholder is the endpoint's stand-in for its credential, shaped like
// the real one so clients accept it. It is derived from the endpoint, so a
// long-lived proxy hands out the same placeholder across restarts: it names
// the credential, it is not one.
func (f *family) placeholder(endpoint, connection string) string {
	sum := sha256.Sum256([]byte("telltale-placeholder\x00" + endpoint + "\x00" + connection))
	return f.prefix + hex.EncodeToString(sum[:])[:40]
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

// graphqlQuery reports whether document defines only queries and
// fragments: every top-level definition is a bare selection set or starts
// with query or fragment, strings and comments skipped.
func graphqlQuery(document string) bool {
	depth, operations := 0, 0
	for i := 0; i < len(document); i++ {
		switch c := document[i]; {
		case c == '#':
			for i < len(document) && document[i] != '\n' {
				i++
			}
		case c == '"':
			for i++; i < len(document) && document[i] != '"'; i++ {
				if document[i] == '\\' {
					i++
				}
			}
		case c == '{' || c == '(':
			if depth == 0 && c == '{' {
				operations++
			}
			depth++
		case c == '}' || c == ')':
			depth--
		case depth == 0 && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'):
			start := i
			for i < len(document) && (document[i] >= 'a' && document[i] <= 'z' || document[i] >= 'A' && document[i] <= 'Z' || document[i] >= '0' && document[i] <= '9' || document[i] == '_') {
				i++
			}
			if word := document[start:i]; word == "mutation" || word == "subscription" {
				return false
			}
			i--
		}
	}
	return operations > 0 && depth == 0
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
	}
	return globMatch(pattern, target)
}

// validAction is what an endpoint refuses of an action at load: a verb its
// connection type does not know, or a bare action that names no operation.
func validAction(f *family, target, verb string) error {
	if target == "" {
		if !f.namesOperation(verb) {
			return fmt.Errorf("a bare action must name an operation, such as %s:%s or %s", f.target, verb, firstOr(f.operations, "an operation"))
		}
		return nil
	}
	if verb == "*" || slices.Contains(f.verbs, verb) || f.namesOperation(verb) {
		return nil
	}
	if len(f.operations) > 0 {
		return fmt.Errorf("verb %q is not one of %s, nor an operation telltale knows", verb, strings.Join(append([]string{"*"}, f.verbs...), ", "))
	}
	return fmt.Errorf("verb %q is not one of %s", verb, strings.Join(append([]string{"*"}, f.verbs...), ", "))
}

func firstOr(values []string, fallback string) string {
	if len(values) == 0 {
		return fallback
	}
	return values[0]
}
