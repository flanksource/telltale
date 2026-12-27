// Package egress is the http-family credential dispatcher an HTTP proxy
// enforces: each endpoint routes requests to a connection, which
// authenticates them upstream. A client holds only the endpoint's
// placeholder; a placeholder anywhere but the endpoint's credential header,
// or sent to another endpoint, is rejected as exfiltration, never stripped.
package egress

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	cedargo "github.com/cedar-policy/cedar-go"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

	"github.com/flanksource/telltale/pkg/proxy/endpoint"
)

// family is what telltale knows of one connection type: the header its
// credential travels in and how a request decodes to an access.
type family struct {
	header     string
	defaultURL string
	// caseless targets are compared lowercased, as the upstream treats them.
	caseless bool
	// scheme prefixes the credential when the dispatcher sets the header
	// itself; http connections set it through their own transport.
	scheme string
	access func(r *http.Request, rel string, body []byte) access
	// vocabulary is what EgressPolicies can say about its requests.
	vocabulary vocabulary
	// literal families have rules on the path as it is written.
	literal bool
	// judged families are authorized by their connection's own policies, and
	// not by EgressPolicies.
	judged bool
}

// families are keyed by commons-db's connection types, named here so that this
// package needs no database.
var families = map[string]*family{
	"http": {
		header: "Authorization", vocabulary: httpVocabulary, literal: true,
		access: func(r *http.Request, rel string, _ []byte) access {
			return access{target: rel, action: "http:" + r.Method, groups: []string{endpoint.MethodGroup(r.Method)}, resource: cedargo.NewEntityUID("Path", cedargo.String(rel))}
		},
	},
	"github": {
		header: "Authorization", scheme: "Bearer", defaultURL: "https://api.github.com",
		caseless: true, access: githubAccess, vocabulary: githubVocabulary,
	},
	"anthropic": {
		header: "X-Api-Key", defaultURL: "https://api.anthropic.com",
		access: aiAccess("anthropic"), vocabulary: aiVocabulary("anthropic"),
	},
	"openai": {
		header: "Authorization", scheme: "Bearer", defaultURL: "https://api.openai.com",
		access: aiAccess("openai"), vocabulary: aiVocabulary("openai"),
	},
	"cloudflare": {
		header: "Authorization", scheme: "Bearer", defaultURL: "https://api.cloudflare.com",
		judged: true, access: func(*http.Request, string, []byte) access { return access{target: "cloudflare"} },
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

// Address is where a connection type's requests go without an address of their own,
// or empty where they need one.
func Address(connectionType string) string { return families[connectionType].defaultURL }

// githubAccess decodes a REST route to its repository, its organization, or
// GitHub's user, gists or other, and to its operation when the operation table
// has it, or else its method; a GraphQL document to a query or a mutation by
// its operation type, never by the client-chosen operationName. Segments are
// unescaped and lowercased as GitHub resolves them, so FlankSource or
// flanksourc%65 is flanksource.
func githubAccess(r *http.Request, rel string, body []byte) access {
	if rel == "/graphql" {
		var request struct {
			Query string `json:"query"`
		}
		operation, group := "graphql/mutation", endpoint.Write
		if json.Unmarshal(body, &request) == nil && graphqlQuery(request.Query) {
			operation, group = "graphql/query", endpoint.Read
		}
		return access{target: "graphql", action: "github:" + operation, groups: githubGroups(operation, group), resource: cedargo.NewEntityUID("GitHub", "graphql")}
	}
	parts := strings.Split(strings.TrimPrefix(rel, "/"), "/")
	for i, part := range parts {
		if unescaped, err := url.PathUnescape(part); err == nil {
			part = unescaped
		}
		parts[i] = strings.ToLower(part)
	}
	found := access{target: "github", action: "github:" + r.Method, groups: []string{endpoint.MethodGroup(r.Method)}, resource: cedargo.NewEntityUID("GitHub", "other")}
	if operation := githubOperationID(r.Method, parts); operation != "" {
		found.action, found.groups = "github:"+operation, githubGroups(operation, endpoint.MethodGroup(r.Method))
	}
	switch {
	case len(parts) >= 3 && parts[0] == "repos":
		owner := cedargo.NewEntityUID("Organization", cedargo.String(parts[1]))
		found.target, found.within = parts[1]+"/"+parts[2], &owner
		found.resource = cedargo.NewEntityUID("Repository", cedargo.String(found.target))
	case parts[0] == "user":
		found.target, found.resource = "user", cedargo.NewEntityUID("GitHub", "user")
	case parts[0] == "gists":
		found.target, found.resource = "gist", cedargo.NewEntityUID("GitHub", "gists")
	case len(parts) >= 2 && parts[0] == "orgs":
		found.target, found.resource = "org:"+parts[1], cedargo.NewEntityUID("Organization", cedargo.String(parts[1]))
	}
	return found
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

// aiAccess decodes a request to the model its body names, if it does: any POST
// is a call. The name is read as strictly as it can be, or "Model" beside "model"
// would have telltale decide on another one than the service uses. A batch has a
// model for each of its requests, and so none that it is for.
func aiAccess(service string) func(*http.Request, string, []byte) access {
	return func(r *http.Request, rel string, body []byte) access {
		var request struct {
			Model string `json:"model"`
		}
		group := endpoint.MethodGroup(r.Method)
		if r.Method == http.MethodPost {
			group = endpoint.Call
		}
		api := cedargo.NewEntityUID("AI", cedargo.String(service))
		found := access{target: "ai", action: service + ":" + group, groups: []string{group}, resource: api}
		if !strings.HasSuffix(rel, "/batches") && jsonv2.Unmarshal(body, &request) == nil && request.Model != "" {
			found.target, found.within = "model/"+request.Model, &api
			found.resource = cedargo.NewEntityUID("Model", cedargo.String(request.Model))
			found.attributes = cedargo.RecordMap{"name": cedargo.String(request.Model)}
		}
		return found
	}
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

// targetMatch matches an endpoint's match against a decoded target.
func (f *family) targetMatch(pattern, target string) bool {
	if f.caseless {
		pattern = strings.ToLower(pattern)
		target = strings.ToLower(target)
	}
	return globMatch(pattern, target)
}
