// Command cloudflareops writes the table of Cloudflare API operations that the
// Cloudflare gateway's policies can name, and the Cedar schema that checks
// them, from the OpenAPI description Cloudflare publishes, at a pinned commit
// of cloudflare/api-schemas. Run from the repository root by `task generate`.
//
// It prints what changed for policies: copy that into the pull request that
// moves the commit forward, because an operation added to a permission is
// allowed at once by every policy that names the permission.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

const (
	commit = "194ec6f335455631b89ae8d33a1ceb991831076b"
	source = "https://raw.githubusercontent.com/cloudflare/api-schemas/" + commit + "/openapi.json"
	table  = "pkg/proxy/cloudflare/operations_gen.go"
	base   = "hack/cloudflareops/base.cedarschema"
	schema = "gateway/src/gateway.cedarschema"
)

// refused are changes that no policy may allow, by the start of their path
// below the account.
var refused = []string{
	// They would give a caller access that does not go through the gateway.
	"tokens", "members", "iam", "roles", "sso_connectors", "move", "r2/temp-access-credentials",
	// They deploy Workers that the gateway has not read: from a repository, or by an ID that hides which Worker it is.
	"builds", "workers/workers", "workers/services", "workers/dispatch",
	// They attach databases and more to a site, which the gateway does not read.
	"pages/projects",
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	document, err := load()
	if err != nil {
		return err
	}
	operations, err := document.operations()
	if err != nil {
		return err
	}
	report(cloudflare.Operations[:], operations)
	if err := writeTable(operations, document); err != nil {
		return err
	}
	return writeSchema(operations)
}

type document struct {
	raw   map[string]any
	Paths map[string]map[string]json.RawMessage `json:"paths"`
}

func load() (*document, error) {
	response, err := http.Get(source)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", source, response.Status)
	}
	var text bytes.Buffer
	if _, err := text.ReadFrom(response.Body); err != nil {
		return nil, err
	}
	d := &document{}
	if err := json.Unmarshal(text.Bytes(), d); err != nil {
		return nil, err
	}
	return d, json.Unmarshal(text.Bytes(), &d.raw)
}

type described struct {
	Groups      []string `json:"x-api-token-group"`
	RequestBody any      `json:"requestBody"`
}

type key struct{ method, path string }

func (d *document) operations() ([]cloudflare.Operation, error) {
	found := map[key]map[string]bool{}
	for path, item := range d.Paths {
		for method, raw := range item {
			if method = strings.ToUpper(method); !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}, method) {
				continue
			}
			var operation described
			if err := json.Unmarshal(raw, &operation); err != nil {
				return nil, fmt.Errorf("%s %s: %w", method, path, err)
			}
			for _, pattern := range patterns(path) {
				_, read := cloudflare.RouteOf(method, pattern)
				if !read {
					allowed, err := d.allowed(method, pattern, operation)
					if err != nil {
						return nil, err
					}
					if !allowed {
						continue
					}
				}
				k := key{method, pattern}
				if found[k] == nil {
					found[k] = map[string]bool{}
				}
				for _, group := range operation.Groups {
					if name := permission(group); !readsOnly(name) || method == "GET" {
						found[k][name] = true
					}
				}
			}
		}
	}
	named, err := names(slices.Collect(maps.Keys(found)))
	if err != nil {
		return nil, err
	}
	var operations []cloudflare.Operation
	for k, groups := range found {
		if route, ok := cloudflare.RouteOf(k.method, k.path); ok {
			for _, group := range strings.Fields(route.Groups) {
				groups[group] = true
			}
		}
		operations = append(operations, cloudflare.Operation{Method: k.method, Path: k.path, Name: named[k], Groups: strings.Join(slices.Sorted(maps.Keys(groups)), " ")})
	}
	slices.SortFunc(operations, func(a, b cloudflare.Operation) int {
		return strings.Compare(a.Path+" "+a.Method, b.Path+" "+b.Method)
	})
	return operations, nil
}

var (
	parameter = regexp.MustCompile(`^\{[^{}]*\}$`)
	plain     = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)
)

// patterns are path as the gateway matches it, for an account and a zone if
// it serves both. Only requests about one account or zone are taken, and of those
// about a zone itself only the one that reads it: see allowed.
func patterns(path string) []string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, part := range parts {
		if parameter.MatchString(part) {
			parts[i] = "{}"
		} else if !plain.MatchString(part) {
			return nil // The gateway takes no path that could be written in two ways.
		}
	}
	if len(parts) == 2 && parts[0] == "zones" && parts[1] == "{}" {
		return []string{"zones/{}"}
	}
	if len(parts) < 3 || parts[1] != "{}" {
		return nil
	}
	rest := strings.Join(parts[2:], "/")
	switch parts[0] {
	case "accounts", "zones":
		return []string{strings.Join(parts, "/")}
	case "{}":
		return []string{"accounts/{}/" + rest, "zones/{}/" + rest}
	}
	return nil
}

// allowed is whether a policy may allow an operation telltale does not read
// itself.
func (d *document) allowed(method, pattern string, operation described) (bool, error) {
	if method == "GET" {
		return true, nil
	}
	if pattern == "zones/{}" {
		return false, nil // It would change or delete the zone itself.
	}
	rest, account := strings.CutPrefix(pattern, "accounts/{}/")
	for _, start := range refused {
		if account && (rest == start || strings.HasPrefix(rest, start+"/")) {
			return false, nil
		}
	}
	content, _ := d.resolve(field(d.resolve(operation.RequestBody), "content")).(map[string]any)
	if len(content) == 0 {
		return true, nil
	}
	body, readable := content["application/json"]
	if !readable {
		return false, nil
	}
	for _, name := range []string{"bindings", "d1_databases"} {
		if d.mentions(field(body, "schema"), name, map[string]bool{}) {
			return false, fmt.Errorf("%s %s attaches %s to a Worker: read them in pkg/proxy/cloudflare, or refuse it here", method, pattern, name)
		}
	}
	return true, nil
}

func field(value any, name string) any {
	fields, _ := value.(map[string]any)
	return fields[name]
}

func (d *document) resolve(value any) any {
	for {
		reference, ok := field(value, "$ref").(string)
		if !ok {
			return value
		}
		value = d.raw
		for _, part := range strings.Split(strings.TrimPrefix(reference, "#/"), "/") {
			value = field(value, strings.NewReplacer("~1", "/", "~0", "~").Replace(part))
		}
	}
}

// mentions is whether a schema has a property of this name anywhere.
func (d *document) mentions(value any, name string, seen map[string]bool) bool {
	if reference, ok := field(value, "$ref").(string); ok {
		if seen[reference] {
			return false
		}
		seen[reference] = true
		value = d.resolve(value)
	}
	switch value := value.(type) {
	case map[string]any:
		if _, ok := field(value["properties"], name).(map[string]any); ok {
			return true
		}
		for _, inner := range value {
			if d.mentions(inner, name, seen) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(value, func(inner any) bool { return d.mentions(inner, name, seen) })
	}
	return false
}

var between = regexp.MustCompile(`[^a-z0-9-]+`)

// permission is a name of Cloudflare's as policies write it: D1 Write is
// d1:write.
func permission(name string) string {
	name = strings.ReplaceAll(strings.ToLower(name), "read-only", "readonly")
	return strings.Trim(between.ReplaceAllString(name, ":"), ":")
}

func readsOnly(permission string) bool {
	return strings.HasSuffix(permission, ":read") || strings.HasSuffix(permission, ":readonly")
}

// names gives every operation a name: the fixed words of its path and what it
// does, such as d1:database:create, with account or zone in front where both
// have it. Of two that would still share a name, the one with fewer
// parameters keeps it and the other gets -one, as in dns_records:delete-one.
// A name stays with its operation when others come.
func names(keys []key) (map[key]string, error) {
	slices.SortFunc(keys, func(a, b key) int {
		if by := strings.Count(a.path, "{}") - strings.Count(b.path, "{}"); by != 0 {
			return by
		}
		return strings.Compare(a.path+a.method, b.path+b.method)
	})
	items := map[string]bool{}
	short := map[string]int{}
	for _, k := range keys {
		if collection, ok := strings.CutSuffix(k.path, "/{}"); ok {
			items[collection] = true
		}
	}
	for _, k := range keys {
		short[k.short(items)]++
	}
	named, taken := map[key]string{}, map[string]key{}
	for _, route := range cloudflare.Routes() {
		taken[route.Name] = key{}
	}
	for _, old := range cloudflare.Operations {
		if k := (key{old.Method, old.Path}); slices.Contains(keys, k) {
			if _, read := cloudflare.RouteOf(k.method, k.path); !read {
				named[k], taken[old.Name] = old.Name, k
			}
		}
	}
	for _, k := range keys {
		if route, read := cloudflare.RouteOf(k.method, k.path); read {
			named[k] = route.Name
		}
		if named[k] != "" {
			continue
		}
		name := k.short(items)
		if _, used := taken[name]; used || short[name] > 1 {
			name = strings.TrimSuffix(k.path[:strings.Index(k.path, "/")], "s") + ":" + name
		}
		for _, suffix := range []string{"", "-one", "-other"} {
			if _, used := taken[name+suffix]; !used {
				named[k], taken[name+suffix] = name+suffix, k
				break
			}
		}
		if named[k] == "" {
			return nil, fmt.Errorf("%s %s needs a name other than %s", k.method, k.path, name)
		}
	}
	return named, nil
}

func (k key) short(items map[string]bool) string {
	var words []string
	parts := strings.Split(k.path, "/")[2:]
	for _, part := range parts {
		if part != "{}" {
			words = append(words, strings.ToLower(part))
		}
	}
	if len(words) == 0 {
		words = []string{strings.TrimSuffix(strings.Split(k.path, "/")[0], "s")}
	}
	verb := strings.ToLower(k.method)
	switch {
	case k.method == "POST":
		verb = "create"
	case k.method == "GET" && items[k.path]:
		verb = "list"
	}
	return strings.Join(append(words, verb), ":")
}

func writeTable(operations []cloudflare.Operation, d *document) error {
	var out bytes.Buffer
	fmt.Fprintf(&out, "// Code generated by hack/cloudflareops from cloudflare/api-schemas %s; DO NOT EDIT.\n\npackage cloudflare\n\n", commit)
	out.WriteString("// Operations are the requests a policy can allow.\nvar Operations = [...]Operation{\n")
	for _, o := range operations {
		fmt.Fprintf(&out, "\t{%q, %q, %q, %q},\n", o.Method, o.Path, o.Name, o.Groups)
	}
	secrets, headers := map[string]bool{}, map[string]bool{}
	d.collect(d.raw, secrets, headers)
	list := func(comment, name string, values map[string]bool) {
		fmt.Fprintf(&out, "}\n\n// %s\nvar %s = []string{\n", comment, name)
		for _, value := range slices.Sorted(maps.Keys(values)) {
			fmt.Fprintf(&out, "\t%q,\n", value)
		}
	}
	list("secretFields are the names of fields that Cloudflare marks as secret, in lowercase.", "secretFields", secrets)
	list("meaningfulHeaders are headers that change what a request does.", "meaningfulHeaders", headers)
	out.WriteString("}\n")
	formatted, err := format.Source(out.Bytes())
	if err != nil {
		return err
	}
	return os.WriteFile(table, formatted, 0o644)
}

// harmless are headers whose loss changes nothing: how a body is written, and
// what a client sends by itself.
var harmless = []string{"accept", "content-type", "content-length", "idempotency-key", "prefer", "api-version"}

var digits = regexp.MustCompile(`^[0-9]+$`)

// collect finds the fields marked secret, and the headers operations take.
func (d *document) collect(value any, secrets, headers map[string]bool) {
	switch value := value.(type) {
	case map[string]any:
		if name, ok := value["name"].(string); ok && value["in"] == "header" && !slices.Contains(harmless, strings.ToLower(name)) {
			headers[strings.ToLower(name)] = true
		}
		if properties, ok := value["properties"].(map[string]any); ok {
			for name, property := range properties {
				if name == "id" || digits.MatchString(name) {
					continue // Marked in one place, and what policies compare in all others.
				}
				resolved := d.resolve(property)
				if field(resolved, "x-sensitive") == true || field(resolved, "writeOnly") == true || field(resolved, "format") == "password" ||
					field(property, "x-sensitive") == true || field(property, "writeOnly") == true {
					secrets[strings.ToLower(name)] = true
				}
			}
		}
		for _, inner := range value {
			d.collect(inner, secrets, headers)
		}
	case []any:
		for _, inner := range value {
			d.collect(inner, secrets, headers)
		}
	}
}

// writeSchema adds the actions and permissions to the part of the schema that
// is written by hand.
func writeSchema(operations []cloudflare.Operation) error {
	written, err := os.ReadFile(base)
	if err != nil {
		return err
	}
	type action struct {
		groups, resources map[string]bool
	}
	actions, groups := map[string]action{}, map[string]bool{}
	add := func(o cloudflare.Operation, resource string) {
		a, ok := actions[o.Name]
		if !ok {
			a = action{map[string]bool{}, map[string]bool{}}
			actions[o.Name] = a
		}
		a.resources[resource] = true
		for _, group := range append(strings.Fields(o.Groups), endpoint.MethodGroup(o.Method)) {
			a.groups[group], groups[group] = true, true
		}
	}
	for _, o := range operations {
		if route, read := cloudflare.RouteOf(o.Method, o.Path); read {
			add(o, route.Resource)
		} else {
			add(o, cloudflare.ResourceType(o.Method, o.Path))
		}
	}
	for _, route := range cloudflare.Routes() {
		add(route.Operation, route.Resource)
	}
	for name := range actions {
		if groups[name] {
			return fmt.Errorf("%s is an operation and a permission", name)
		}
	}
	alike := map[string][]string{}
	for name, a := range actions {
		shape := fmt.Sprintf(" in [%s]\n  appliesTo { principal: Workload, resource: [%s], context: Request };\n",
			quoted(slices.Sorted(maps.Keys(a.groups))), strings.Join(slices.Sorted(maps.Keys(a.resources)), ", "))
		alike[shape] = append(alike[shape], name)
	}
	var out bytes.Buffer
	out.Write(written)
	out.WriteString("\n// Who asks. A job is a Workload of the issuer \"github\", and its claims are also in the context.\n" + principal.Schema + "\n")
	fmt.Fprintf(&out, "\n// From here on, written by hack/cloudflareops from cloudflare/api-schemas %s.\n\n// Cloudflare's permissions, and read, write and delete.\naction %s;\n", commit, quoted(slices.Sorted(maps.Keys(groups))))
	var declarations []string
	for shape, names := range alike {
		slices.Sort(names)
		declarations = append(declarations, "action "+quoted(names)+strings.Replace(shape, " in []", "", 1))
	}
	slices.Sort(declarations)
	for _, declaration := range declarations {
		out.WriteString("\n" + declaration)
	}
	return os.WriteFile(schema, out.Bytes(), 0o644)
}

func quoted(names []string) string {
	var out []string
	for _, name := range names {
		out = append(out, fmt.Sprintf("%q", name))
	}
	return strings.Join(out, ", ")
}

// report prints what an update means for policies.
func report(before, after []cloudflare.Operation) {
	old := map[key]cloudflare.Operation{}
	permissions := map[string]bool{}
	for _, o := range before {
		old[key{o.Method, o.Path}] = o
		for _, group := range strings.Fields(o.Groups) {
			permissions[group] = true
		}
	}
	widened := map[string][]string{}
	added := 0
	for _, o := range after {
		k := key{o.Method, o.Path}
		was, known := old[k]
		if !known {
			added++
		}
		for _, group := range strings.Fields(o.Groups) {
			if permissions[group] && !slices.Contains(strings.Fields(was.Groups), group) {
				widened[group] = append(widened[group], o.Name)
			}
		}
		delete(old, k)
	}
	fmt.Printf("%d operations, %d of them new\n", len(after), added)
	for _, group := range slices.Sorted(maps.Keys(widened)) {
		fmt.Printf("- `%s` now also allows %s\n", group, strings.Join(widened[group], ", "))
	}
	for _, o := range slices.SortedFunc(maps.Values(old), func(a, b cloudflare.Operation) int { return strings.Compare(a.Name, b.Name) }) {
		fmt.Printf("- `%s` is gone\n", o.Name)
	}
}
