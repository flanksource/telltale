// Package cloudflare names what a request to Cloudflare's API would do: its
// operation, the resource it acts on and what it attaches. It reads the
// requests Wrangler sends to deploy a Worker, apply D1 migrations and upload
// R2 objects itself, and knows others from Cloudflare's own description of
// its API; everything else, and anything it cannot read in full, is an error,
// so a caller that refuses errors allows nothing it has not judged.
package cloudflare

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/endpoint"
)

const apiPrefix = "/client/v4/"

// Request is one API request. Body is its decoded JSON, or for a Worker's
// upload its metadata part; the caller must send exactly this body on.
type Request struct {
	Method string `json:"method"`
	// Target is the path and query as sent, still escaped.
	Target string `json:"target"`
	Body   any    `json:"body"`
}

// BodyKind is how a request's body must be read to judge it. The route says,
// never the request's own content type: an uploaded object may be JSON.
type BodyKind string

const (
	// BodyNone is a request that must not have a body.
	BodyNone BodyKind = "none"
	// BodyJSON is judged whole.
	BodyJSON BodyKind = "json"
	// BodyOptional is JSON, or nothing.
	BodyOptional BodyKind = "optional"
	// BodyVersion is a multipart upload whose metadata part is judged.
	BodyVersion BodyKind = "version"
	// BodyObject is a file, forwarded without being read.
	BodyObject BodyKind = "object"
)

// Resource is what an operation acts on.
type Resource struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Access is what a request would do.
type Access struct {
	Operation string   `json:"operation"`
	Resource  Resource `json:"resource"`
	// Key is the R2 object an upload writes.
	Key string `json:"key,omitempty"`
	// Attachments are the resources outside the Worker that a version would
	// be able to use, as <kind>:<id>.
	Attachments []string `json:"attachments,omitempty"`
	// Hostnames are the addresses the request makes the Worker answer on.
	Hostnames []string `json:"hostnames,omitempty"`
	// Databases are the names of the D1 databases it reaches, by ID, as far
	// as they are known.
	Databases map[string]string `json:"databases,omitempty"`
	Details   *Details          `json:"-"`
}

// DatabaseIDs are the D1 databases it reaches or attaches.
func (a Access) DatabaseIDs() []string {
	var ids []string
	if a.Resource.Type == "D1Database" && a.Resource.ID != newDatabase {
		ids = append(ids, a.Resource.ID)
	}
	for _, attachment := range a.Attachments {
		if id, ok := strings.CutPrefix(attachment, "d1:"); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// Changes is whether a request that changes something changes this Worker.
func (a Access) Changes(worker string) bool {
	if a.Resource.Type == "Worker" {
		return strings.EqualFold(a.Resource.ID, worker)
	}
	return a.Details != nil && (strings.EqualFold(a.Details.Body["service"], worker) || strings.EqualFold(a.Details.Body["script"], worker))
}

// String says it in words, with everything a rule may have refused it for.
func (a Access) String() string {
	text := a.Operation + " " + a.Resource.Type + " " + a.Resource.ID
	if name := a.Databases[a.Resource.ID]; name != "" {
		text += " (" + name + ")"
	}
	if extras := slices.Concat(a.Attachments, a.Hostnames); len(extras) > 0 {
		text += " with " + strings.Join(extras, ", ")
	}
	if a.Key != "" {
		text += " as " + a.Key
	}
	return text
}

// route is one request telltale knows. {} in pattern captures one segment, a
// final {*} one or more.
type route struct {
	method, pattern, operation, resource string
	// query are the options the request may carry.
	query []string
	// inspect judges the body and fills in what the path does not say. A
	// route without one takes no body.
	inspect func(access *Access, body any) error
	// body is how to read the body, when it is not JSON for inspect.
	body BodyKind
	// groups are Cloudflare's permissions that cover it, for a request that
	// is missing from Cloudflare's description.
	groups string
}

func (r route) bodyKind() BodyKind {
	switch {
	case r.body != "":
		return r.body
	case r.inspect != nil:
		return BodyJSON
	}
	return BodyNone
}

const scripts = "accounts/{account}/workers/scripts"

var routes = []route{
	{method: "POST", pattern: "accounts/{account}/d1/database/{}/query", operation: "d1:query", resource: "D1Database", inspect: fields("sql", "params")},
	{method: "GET", pattern: "accounts/{account}/r2/buckets/{}", operation: "r2:read", resource: "Bucket", groups: "workers:r2:storage:read workers:r2:storage:write"},
	{method: "PUT", pattern: "accounts/{account}/r2/buckets/{}/objects/{*}", operation: "r2:put", resource: "Bucket", body: BodyObject},
	{method: "GET", pattern: scripts, operation: "account:list-workers", resource: "Account"},
	{method: "GET", pattern: "accounts/{account}/workers/subdomain", operation: "account:read-subdomain", resource: "Account"},
	{method: "GET", pattern: "accounts/{account}/workers/workers/{}", operation: "worker:read", resource: "Worker"},
	{method: "GET", pattern: "accounts/{account}/workers/services/{}", operation: "worker:read", resource: "Worker", groups: "workers:scripts:read workers:scripts:write"},
	{method: "GET", pattern: scripts + "/{}/secrets", operation: "worker:read", resource: "Worker"},
	{method: "GET", pattern: scripts + "/{}/deployments", operation: "worker:read", resource: "Worker"},
	{method: "GET", pattern: scripts + "/{}/settings", operation: "worker:read", resource: "Worker"},
	{method: "GET", pattern: scripts + "/{}/schedules", operation: "worker:read", resource: "Worker"},
	{method: "GET", pattern: scripts + "/{}/subdomain", operation: "worker:read", resource: "Worker"},
	{method: "POST", pattern: scripts + "/{}/assets-upload-session", operation: "worker:upload-assets", resource: "Worker", inspect: fields("manifest")},
	// This one goes live at once; a version waits to be deployed.
	{method: "PUT", pattern: scripts + "/{}", operation: "worker:replace", resource: "Worker", query: []string{"excludeScript", "bindings_inherit"}, inspect: inspectVersion, body: BodyVersion},
	{method: "POST", pattern: scripts + "/{}/versions", operation: "worker:upload", resource: "Worker", query: []string{"bindings_inherit"}, inspect: inspectVersion, body: BodyVersion},
	{method: "POST", pattern: scripts + "/{}/deployments", operation: "worker:deploy", resource: "Worker", inspect: fields("strategy", "versions", "annotations")},
	{method: "PATCH", pattern: scripts + "/{}/script-settings", operation: "worker:configure", resource: "Worker", inspect: inspectSettings},
	{method: "POST", pattern: scripts + "/{}/subdomain", operation: "worker:configure", resource: "Worker", inspect: inspectSubdomain},
	{method: "PUT", pattern: scripts + "/{}/schedules", operation: "worker:schedule", resource: "Worker", inspect: inspectSchedules},
	{method: "PUT", pattern: scripts + "/{}/domains/records", operation: "worker:set-domains", resource: "Worker", inspect: inspectDomains, groups: "workers:scripts:write"},
	{method: "GET", pattern: "zones", operation: "zone:find", resource: "Zone", query: []string{"name", "account.id"}, groups: "zone:zone:read"},
	{method: "GET", pattern: "zones/{}/workers/routes", operation: "zone:read-routes", resource: "Zone"},
}

// Body is how to read the body of a request to target.
func Body(account, method, target string) (BodyKind, error) {
	path, _, err := split(target)
	if err != nil {
		return "", err
	}
	for _, route := range routes {
		if _, _, ok := route.match(account, method, path); ok {
			return route.bodyKind(), nil
		}
	}
	if _, ok := find(method, path); !ok {
		return "", unknown(method, path)
	}
	if method == "GET" {
		return BodyNone, nil
	}
	return BodyOptional, nil
}

func unknown(method string, path []string) error {
	return fmt.Errorf("%s %s is not a request this gateway knows", method, strings.Join(path, "/"))
}

// Decode names what r would do in account.
func Decode(account string, r Request) (Access, error) {
	path, query, err := split(r.Target)
	if err != nil {
		return Access{}, err
	}
	operation, listed := find(r.Method, path)
	for _, route := range routes {
		id, key, ok := route.match(account, r.Method, path)
		if !ok {
			continue
		}
		access, err := route.decode(account, Resource{Type: route.resource, ID: id}, key, query, r.Body)
		if err != nil {
			return Access{}, fmt.Errorf("%s: %w", route.operation, err)
		}
		access.Details = details(path)
		access.Details.Fields = topLevel(r.Body)
		access.Details.Groups = strings.Fields(route.groups)
		if listed {
			access.Details.Groups = strings.Fields(operation.Groups)
		}
		access.Details.Groups = append(access.Details.Groups, endpoint.MethodGroup(r.Method))
		return access, nil
	}
	if !listed {
		return Access{}, unknown(r.Method, path)
	}
	access, err := decodeOperation(account, operation, path, query, r.Body)
	if err != nil {
		return Access{}, err
	}
	access.Details.Groups = append(strings.Fields(operation.Groups), endpoint.MethodGroup(r.Method))
	return access, nil
}

func (r route) decode(account string, resource Resource, key string, query url.Values, body any) (Access, error) {
	access := Access{Operation: r.operation, Resource: resource, Key: key}
	if err := r.allowQuery(query); err != nil {
		return Access{}, err
	}
	if err := canonical(resource.ID); resource.Type == "D1Database" && err != nil {
		return Access{}, err
	}
	if r.operation == "zone:find" {
		if query.Get("account.id") != account || query.Get("name") == "" {
			return Access{}, errors.New("needs a name and this account's id")
		}
		access.Resource.ID = query.Get("name")
	}
	if r.inspect == nil {
		if body != nil {
			return Access{}, errors.New("takes no JSON body")
		}
		return access, nil
	}
	err := r.inspect(&access, body)
	return access, err
}

// segment is a path segment every program writes and reads the same way: only
// characters no URL encoder escapes. Dots that navigate are refused in split.
var segment = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

func split(target string) ([]string, url.Values, error) {
	rawPath, rawQuery, _ := strings.Cut(target, "?")
	rel, ok := strings.CutPrefix(rawPath, apiPrefix)
	if !ok {
		return nil, nil, fmt.Errorf("path does not start with %s", apiPrefix)
	}
	path := strings.Split(rel, "/")
	for _, s := range path {
		if !segment.MatchString(s) || s == "." || s == ".." {
			return nil, nil, fmt.Errorf("path segment %q is empty, escaped or ambiguous", s)
		}
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, nil, errors.New("query cannot be read")
	}
	return path, query, nil
}

func (r route) match(account, method string, path []string) (id, key string, ok bool) {
	pattern := strings.Split(r.pattern, "/")
	if r.method != method || len(path) < len(pattern) {
		return "", "", false
	}
	if pattern[0] == "accounts" {
		id = account
	}
	for i, p := range pattern {
		switch {
		case p == "{*}":
			return id, strings.Join(path[i:], "/"), true
		case p == "{account}":
			if path[i] != account {
				return "", "", false
			}
		case p == "{}":
			id = path[i]
		case p != path[i]:
			return "", "", false
		}
	}
	return id, "", len(path) == len(pattern)
}

func (r route) allowQuery(query url.Values) error {
	for name, values := range query {
		known := false
		for _, allowed := range r.query {
			known = known || name == allowed
		}
		if !known || len(values) != 1 {
			return fmt.Errorf("query option %q is unknown or repeated", name)
		}
	}
	if inherit := query.Get("bindings_inherit"); inherit != "" && inherit != "strict" {
		return fmt.Errorf("bindings_inherit %q is not strict", inherit)
	}
	return nil
}
