package main

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"sigs.k8s.io/yaml"
)

// manyFields is how many a table of one field can have before each field in it gets a
// heading of its own.
const manyFields = 40

// external are fields that commons-db declares, so a description of one belongs there.
var external = regexp.MustCompile(`^collect\.(query\.(bigquery|http|jaeger|opensearch|opentelemetry|postgrest)\[\]|query\.cloudwatchMetrics\[\]\.metrics\[\]|opensearch\.spans\[\]\.search)\.`)

type customResource struct {
	Spec struct {
		Names struct {
			Kind string `json:"kind"`
		} `json:"names"`
		Versions []struct {
			Schema struct {
				Schema schemaNode `json:"openAPIV3Schema"`
			} `json:"schema"`
		} `json:"versions"`
	} `json:"spec"`
}

type schemaNode struct {
	Type                 string                 `json:"type"`
	Description          string                 `json:"description"`
	Enum                 []any                  `json:"enum"`
	Default              any                    `json:"default"`
	Required             []string               `json:"required"`
	Properties           map[string]*schemaNode `json:"properties"`
	Items                *schemaNode            `json:"items"`
	AdditionalProperties *schemaNode            `json:"additionalProperties"`
}

// schemaField is a node by its path in the resource.
type schemaField struct {
	path     string
	node     *schemaNode
	required bool
}

func decodeCRD(data []byte) (string, *schemaNode, error) {
	var crd customResource
	if err := yaml.Unmarshal(data, &crd); err != nil {
		return "", nil, err
	}
	if len(crd.Spec.Versions) != 1 || crd.Spec.Names.Kind == "" {
		return "", nil, fmt.Errorf("want a CRD with one version, not %d of %q", len(crd.Spec.Versions), crd.Spec.Names.Kind)
	}
	return crd.Spec.Names.Kind, &crd.Spec.Versions[0].Schema.Schema, nil
}

func resourceName(data []byte) (string, error) {
	kind, _, err := decodeCRD(data)
	return strings.ToLower(kind), err
}

// resourceReference is a heading for each field of a CRD's spec, and for its status, with
// a table of what is in it.
func resourceReference(data []byte) (string, error) {
	kind, schema, err := decodeCRD(data)
	if err != nil {
		return "", err
	}
	spec := schema.Properties["spec"]
	if spec == nil || len(spec.Properties) == 0 {
		return "", fmt.Errorf("%s has no fields in spec", kind)
	}
	top := spec.children("")
	if status := schema.Properties["status"]; status != nil {
		top = append(top, schemaField{path: "status", node: status})
	}
	var out strings.Builder
	var missing []error
	for _, field := range top {
		for _, one := range append([]schemaField{field}, field.below()...) {
			if one.node.Description == "" && (kind != "TraceDefinition" || !external.MatchString(one.path)) {
				if !strings.HasPrefix(one.path, "status") {
					one.path = "spec." + one.path
				}
				missing = append(missing, fmt.Errorf("%s: %s has no description", kind, one.path))
			}
		}
		field.write(&out, 3)
	}
	return strings.TrimRight(out.String(), "\n") + "\n", errors.Join(missing...)
}

func (f schemaField) write(out *strings.Builder, depth int) {
	fmt.Fprintf(out, "%s %s\n\n", strings.Repeat("#", depth), prose(f.path))
	lead := code(f.node.typeName()) + ". "
	if f.required {
		lead = "**Required.** " + lead
	}
	out.WriteString(lead + sentences(f.node) + "\n\n")
	below := f.below()
	if len(below) > manyFields && depth < 4 {
		for _, child := range f.node.children(f.path) {
			child.write(out, depth+1)
		}
		return
	}
	rows := make([][]string, 0, len(below))
	for _, one := range below {
		text := prose(one.node.Description)
		if len(one.node.Enum) > 0 || one.node.Default != nil {
			text = sentences(one.node)
		}
		if text == "" {
			text = "—"
		}
		if one.required {
			text = "**Required.** " + text
		}
		rows = append(rows, []string{code(one.path), prose(one.node.typeName()), text})
	}
	out.WriteString(table([]string{"Field", "Type", "Description"}, rows))
}

// below are all fields in f, each before those in it.
func (f schemaField) below() []schemaField {
	var all []schemaField
	for _, child := range f.node.children(f.path) {
		all = append(append(all, child), child.below()...)
	}
	return all
}

// children are the fields directly in n, or in each of its items: first those that are
// required, and then by name.
func (n *schemaNode) children(path string) []schemaField {
	switch {
	case n.Items != nil:
		return n.Items.children(path + "[]")
	case n.AdditionalProperties != nil:
		return n.AdditionalProperties.children(path + ".<name>")
	}
	if path != "" {
		path += "."
	}
	names := slices.Sorted(maps.Keys(n.Properties))
	// commons-db reads an operand of a search as a value or {param: name}, which is
	// reflected as the names of its Go fields.
	names = slices.DeleteFunc(names, func(name string) bool { return name == "Param" || name == "Literal" })
	slices.SortStableFunc(names, func(a, b string) int {
		return boolOrder(slices.Contains(n.Required, a), slices.Contains(n.Required, b))
	})
	fields := make([]schemaField, len(names))
	for i, name := range names {
		fields[i] = schemaField{path: path + name, node: n.Properties[name], required: slices.Contains(n.Required, name)}
	}
	return fields
}

func boolOrder(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

func (n *schemaNode) typeName() string {
	switch {
	case n.Items != nil:
		return "[]" + n.Items.typeName()
	case n.AdditionalProperties != nil:
		return "map[string]" + n.AdditionalProperties.typeName()
	case n.Type == "":
		return "any"
	}
	return n.Type
}

func sentences(n *schemaNode) string {
	text := sentence(n.Description)
	if len(n.Enum) > 0 {
		values := make([]string, len(n.Enum))
		for i, value := range n.Enum {
			values[i] = fmt.Sprint(value)
		}
		text += " One of " + codes(values) + "."
	}
	if n.Default != nil {
		text += " Default " + code(fmt.Sprint(n.Default)) + "."
	}
	return text
}
