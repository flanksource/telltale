package cloudflare

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

//go:generate go run ../../../hack/cloudflareops

// Operation is one request of Cloudflare's API that a policy can allow.
// Operations, in operations_gen.go, is written by `task generate` from the
// description Cloudflare publishes. It leaves out what no policy may allow:
// hack/cloudflareops says what, and why.
type Operation struct {
	Method string
	// Path is without its prefix. {} stands for one segment.
	Path string
	// Name is what policies call it. Requests that telltale reads itself, in
	// routes, share the names it gave them.
	Name string
	// Groups are Cloudflare's permissions that cover it, separated by spaces.
	// A permission to read holds only requests that cannot change anything:
	// the gateway's own token may write, so Cloudflare would not stop them.
	Groups string
}

// find is the operation of a request. Where two fit, the one with a fixed
// word first wins, so workers/scripts/search is never a Worker called search.
func find(method string, path []string) (Operation, bool) {
	var best []string
	var found Operation
	for _, operation := range Operations {
		if operation.Method != method || strings.Count(operation.Path, "/") != len(path)-1 {
			continue
		}
		pattern := strings.Split(operation.Path, "/")
		if fits(pattern, path) && (best == nil || slices.CompareFunc(pattern, best, fixedFirst) < 0) {
			best, found = pattern, operation
		}
	}
	return found, best != nil
}

func fits(pattern, path []string) bool {
	for i, part := range pattern {
		if part != "{}" && part != path[i] {
			return false
		}
	}
	return true
}

func fixedFirst(a, b string) int {
	open := func(part string) int {
		if part == "{}" {
			return 1
		}
		return 0
	}
	return cmp.Compare(open(a), open(b))
}

// Route is a request telltale reads itself.
type Route struct {
	Operation
	// Resource is the type of what it acts on.
	Resource string
}

// RouteOf is the route of a request that has path as its pattern.
func RouteOf(method, path string) (Route, bool) {
	const account = "0"
	segments := strings.Split(strings.ReplaceAll(path, "{}", "x"), "/")
	if segments[0] == "accounts" && len(segments) > 1 {
		segments[1] = account
	}
	for _, r := range routes {
		if _, _, ok := r.match(account, method, segments); ok {
			return r.public(), true
		}
	}
	return Route{}, false
}

// Routes are the requests telltale reads itself.
func Routes() []Route {
	known := make([]Route, 0, len(routes))
	for _, r := range routes {
		known = append(known, r.public())
	}
	return known
}

func (r route) public() Route {
	path := strings.NewReplacer("{account}", "{}", "{*}", "{}").Replace(r.pattern)
	return Route{Operation{r.method, path, r.operation, r.groups}, r.resource}
}

// newDatabase stands for the ID of one that is being created.
const newDatabase = "new"

// ResourceType is the type of what an operation acts on, given its pattern.
func ResourceType(method, path string) string {
	switch parts := append(strings.Split(path, "/"), "", "", "", "", ""); {
	case parts[0] == "zones":
		return "Zone"
	case parts[2] == "workers" && parts[3] == "scripts" && parts[4] == "{}":
		return "Worker"
	case parts[2] == "d1" && parts[3] == "database" && parts[4] == "{}", creates(method, path):
		return "D1Database"
	case parts[2] == "r2" && parts[3] == "buckets" && parts[4] == "{}":
		return "Bucket"
	}
	return "Account"
}

func creates(method, path string) bool {
	return method == "POST" && path == "accounts/{}/d1/database"
}

// decodeOperation judges a request that telltale knows only from Cloudflare's
// description.
func decodeOperation(account string, operation Operation, path []string, query url.Values, body any) (Access, error) {
	if path[0] == "accounts" && path[1] != account {
		return Access{}, fmt.Errorf("%s: account %s is not the one this gateway serves", operation.Name, path[1])
	}
	access := Access{Operation: operation.Name, Resource: Resource{Type: ResourceType(operation.Method, operation.Path), ID: path[1]}}
	access.Details = details(path)
	var err error
	if access.Details.Body, err = readable(body); err != nil {
		return Access{}, fmt.Errorf("%s: %w", operation.Name, err)
	}
	access.Details.Fields = topLevel(body)
	if access.Details.Query, err = options(query); err != nil {
		return Access{}, fmt.Errorf("%s: %w", operation.Name, err)
	}
	switch access.Resource.Type {
	case "Worker", "Bucket", "D1Database":
		if creates(operation.Method, operation.Path) {
			access.Resource.ID = newDatabase
			name := access.Details.Body["name"]
			if name == "" {
				return Access{}, fmt.Errorf("%s: needs a name", operation.Name)
			}
			access.Databases = map[string]string{newDatabase: name}
			break
		}
		access.Resource.ID = path[4]
	}
	if kind := access.Resource.Type; kind == "D1Database" || kind == "Zone" {
		if err := canonical(access.Resource.ID); err != nil {
			return Access{}, fmt.Errorf("%s: %w", operation.Name, err)
		}
	}
	if describe := answersOn[operation.Method+" "+operation.Path]; describe != nil {
		if access.Hostnames, err = describe(body); err != nil {
			return Access{}, fmt.Errorf("%s: %w", operation.Name, err)
		}
	}
	return access, nil
}

// answersOn are the operations that make a Worker answer somewhere, beside
// those in routes.
var answersOn = map[string]func(body any) ([]string, error){
	"PUT accounts/{}/workers/domains":   domain,
	"PUT accounts/{}/workers/subdomain": func(any) ([]string, error) { return []string{"workers.dev"}, nil },
	"POST zones/{}/workers/routes":      pattern,
	"PUT zones/{}/workers/routes/{}":    pattern,
}

func text(body any, name string) string {
	fields, _ := body.(map[string]any)
	value, _ := fields[name].(string)
	return value
}

func domain(body any) ([]string, error) {
	hostname := text(body, "hostname")
	if hostname == "" {
		return nil, errors.New("needs a hostname")
	}
	return []string{hostname}, canonical(hostname)
}

func pattern(body any) ([]string, error) {
	address := text(body, "pattern")
	if _, rest, ok := strings.Cut(address, "://"); ok {
		address = rest
	}
	hostname, _, _ := strings.Cut(address, "/")
	if hostname == "" {
		return nil, errors.New("needs a pattern")
	}
	return []string{hostname}, canonical(hostname)
}

// Details are what a policy can see of a request beside its Access. They may
// hold what a caller wrote, so they are never logged.
type Details struct {
	// Groups are Cloudflare's permissions that cover the operation.
	Groups []string `json:"groups"`
	// Path is what follows the account or zone.
	Path string `json:"path"`
	// Query are the options in the address.
	Query map[string]string `json:"query"`
	// Fields are the names at the top of a JSON body, also of those whose
	// value is hidden.
	Fields []string `json:"fields"`
	// Body holds the body's texts, numbers and switches, each under its path,
	// such as settings.mode or rules.0.id. What may be a secret is left out.
	// For requests telltale reads itself it is empty.
	Body map[string]string `json:"body"`
}

func details(path []string) *Details {
	return &Details{Path: strings.Join(path[min(2, len(path)):], "/"), Query: map[string]string{}, Body: map[string]string{}}
}

func topLevel(body any) []string {
	fields, ok := body.(map[string]any)
	if !ok {
		if body == nil {
			return nil
		}
		return []string{"[]"}
	}
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// options are the query's, each given once.
func options(query url.Values) (map[string]string, error) {
	given := map[string]string{}
	for name, values := range query {
		if len(values) != 1 {
			return nil, fmt.Errorf("query option %q is repeated", name)
		}
		if !hidden(name, values[0]) {
			given[name] = values[0]
		}
	}
	return given, nil
}

func readable(body any) (map[string]string, error) {
	values := map[string]string{}
	return values, read(values, "", body)
}

func read(values map[string]string, path string, value any) error {
	switch value := value.(type) {
	case map[string]any:
		for name, inner := range value {
			// Two ways to write one path would let a caller show a policy
			// something else than Cloudflare reads.
			if name == "" || strings.Contains(name, ".") {
				return fmt.Errorf("the body has a field %q, which this gateway cannot name", name)
			}
			if err := read(values, join(path, name), inner); err != nil {
				return err
			}
		}
	case []any:
		for i, inner := range value {
			if err := read(values, join(path, fmt.Sprint(i)), inner); err != nil {
				return err
			}
		}
	case nil:
	default:
		if text := scalar(value); !hidden(path, text) {
			values[path] = text
		}
	}
	return nil
}

func scalar(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case json.Number:
		return value.String()
	}
	return fmt.Sprint(value)
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// maxShown is longer than any name, ID or address.
const maxShown = 300

// suspicious are words in the names of fields that may hold a secret, beside
// the names that Cloudflare marks, in secretFields. Hiding too much is
// harmless: a policy still sees that the field is there.
var suspicious = regexp.MustCompile(`(?i)secret|passw|token|credential|private|key|jwt|psk|pem|cert|auth|signature|cookie|header|value|text|content|sql|params|config|env|vars`)

// hidden is whether a value stays out of policies. path has every name on the
// way to it. An address may carry a password, or be one, such as a webhook's.
func hidden(path, value string) bool {
	if len(value) > maxShown || strings.Contains(value, "://") {
		return true
	}
	for _, name := range strings.Split(path, ".") {
		if suspicious.MatchString(name) {
			return true
		}
		if _, marked := slices.BinarySearch(secretFields, strings.ToLower(name)); marked {
			return true
		}
	}
	return false
}
