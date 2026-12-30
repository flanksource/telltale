package definition

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
	"sigs.k8s.io/yaml"
)

// CRDFile is where `task generate` writes the CustomResourceDefinition,
// relative to the repository root.
const CRDFile = "crds/" + Group + "_" + Plural + ".yaml"

// schemaKeys are the keywords a CRD's JSONSchemaProps knows; the reflector's
// form hints (x-clicky-*) are dropped from the CRD.
var schemaKeys = []string{
	"type", "format", "title", "description", "enum", "default", "properties", "required", "items",
	"additionalProperties", "nullable", "x-kubernetes-preserve-unknown-fields", "x-kubernetes-list-type", "oneOf", "maxProperties",
}

// dynamicValue is how the reflector describes an interface{} value.
const dynamicValue = "Dynamic response value"

// Schema is the definition's openAPIV3Schema as a structural schema: the one
// reflection of TraceDefinition a form and the CRD share, with every list
// atomic (entry names are optional, so no list can be keyed), free-form
// leaves preserving their fields, and no connection required, as each may be
// a default.
func Schema() (map[string]any, error) { return SchemaOf(TraceDefinition{}) }

// SchemaOf is resource's openAPIV3Schema as a structural schema, reflected the
// way TraceDefinition's is: a resource of this group with a spec.
func SchemaOf(resource any) (map[string]any, error) {
	data, err := json.Marshal(rpc.SchemaForStruct(resource))
	if err != nil {
		return nil, fmt.Errorf("reflect %T schema: %w", resource, err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		return nil, fmt.Errorf("reflect %T schema: %w", resource, err)
	}
	properties, _ := schema["properties"].(map[string]any)
	if properties == nil {
		return nil, fmt.Errorf("reflect %T schema: no properties in %s", resource, data)
	}
	delete(properties, "metadata")
	schema["required"] = []any{"apiVersion", "kind", "spec"}
	converted, err := structural(schema, "")
	if err != nil {
		return nil, err
	}
	// The API server owns metadata's schema; a CRD may only say it is an object.
	converted["properties"].(map[string]any)["metadata"] = map[string]any{"type": "object"}
	return converted, nil
}

// structural rewrites node, at path, into a structural schema node.
func structural(node map[string]any, path string) (map[string]any, error) {
	if ref, ok := node["$ref"]; ok {
		return nil, fmt.Errorf("schema %s refers to %v: the reflector inlines every type, so a $ref is a schema the CRD cannot carry", path, ref)
	}
	if len(node) == 0 || node["description"] == dynamicValue || strings.HasPrefix(fmt.Sprint(node["description"]), "Recursive reference to ") {
		return map[string]any{"x-kubernetes-preserve-unknown-fields": true}, nil
	}
	out := map[string]any{}
	for key, value := range node {
		if slices.Contains(schemaKeys, key) {
			out[key] = value
		}
	}
	if err := structuralChildren(out, path); err != nil {
		return nil, err
	}
	switch {
	case out["type"] == "array":
		out["x-kubernetes-list-type"] = "atomic"
	case out["type"] == "object" && out["properties"] == nil && out["additionalProperties"] == nil:
		out["x-kubernetes-preserve-unknown-fields"] = true
	case out["type"] == nil && out["x-kubernetes-preserve-unknown-fields"] != true:
		return nil, fmt.Errorf("schema %s has no type", path)
	}
	if required, ok := out["required"].([]any); ok {
		required = slices.DeleteFunc(required, func(name any) bool { return name == "connection" })
		if len(required) == 0 {
			delete(out, "required")
		} else {
			out["required"] = required
		}
	}
	return out, nil
}

func structuralChildren(out map[string]any, path string) error {
	if properties, ok := out["properties"].(map[string]any); ok {
		for name, child := range properties {
			converted, err := structural(child.(map[string]any), path+"/"+name)
			if err != nil {
				return err
			}
			properties[name] = converted
		}
	}
	for _, key := range []string{"items", "additionalProperties"} {
		child, ok := out[key].(map[string]any)
		if !ok {
			continue
		}
		converted, err := structural(child, path+"/"+key)
		if err != nil {
			return err
		}
		if converted["x-kubernetes-preserve-unknown-fields"] == true && key == "additionalProperties" {
			delete(out, key)
			out["x-kubernetes-preserve-unknown-fields"] = true
			continue
		}
		out[key] = converted
	}
	return nil
}

// CRD is the CustomResourceDefinition the definitions kubectl-apply against.
func CRD() ([]byte, error) {
	schema, err := Schema()
	if err != nil {
		return nil, err
	}
	return CRDOf(Resource{Kind: Kind, Plural: Plural, Source: "pkg/definition", Schema: schema})
}

// PolicyCRD is the EgressPolicy CustomResourceDefinition.
func PolicyCRD() ([]byte, error) {
	schema, err := SchemaOf(policy.EgressPolicy{})
	if err != nil {
		return nil, err
	}
	return CRDOf(Resource{Kind: policy.Kind, Plural: policy.Plural, Source: "pkg/proxy/policy", Schema: schema})
}

// AccessPolicyCRD is the AccessPolicy CustomResourceDefinition.
func AccessPolicyCRD() ([]byte, error) {
	schema, err := SchemaOf(access.AccessPolicy{})
	if err != nil {
		return nil, err
	}
	return CRDOf(Resource{Kind: access.Kind, Plural: access.Plural, Source: "pkg/access", Schema: schema, Status: true})
}

// VaultPolicyCRD is the VaultPolicy CustomResourceDefinition.
func VaultPolicyCRD() ([]byte, error) {
	schema, err := SchemaOf(vaultpolicy.VaultPolicy{})
	if err != nil {
		return nil, err
	}
	return CRDOf(Resource{Kind: vaultpolicy.Kind, Plural: vaultpolicy.Plural, Source: "pkg/vault/policy", Schema: schema, Status: true})
}

// withStatus adds what whoever uses a resource says about it: whether it is ready, and
// otherwise why not.
func withStatus(schema map[string]any) map[string]any {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	changed := text("When status last changed")
	changed["format"] = "date-time"
	schema["properties"].(map[string]any)["status"] = map[string]any{"type": "object", "description": "Whether the resource is in use, and otherwise why not", "properties": map[string]any{
		"conditions": map[string]any{"type": "array", "description": "One condition, of type Ready", "x-kubernetes-list-type": "map", "x-kubernetes-list-map-keys": []any{"type"}, "items": map[string]any{
			"type": "object", "required": []any{"type", "status", "reason", "message", "lastTransitionTime"},
			"properties": map[string]any{
				"type": text("Always Ready"), "status": text("True if it is"),
				"reason": text("Why, in one word"), "message": text("Why, in full"),
				"lastTransitionTime": changed,
				"observedGeneration": map[string]any{"type": "integer", "format": "int64", "description": "The metadata.generation that this is about"},
			},
		}},
	}}
	return schema
}

// Resource is what a CustomResourceDefinition of this group is made of.
type Resource struct {
	Kind, Plural string
	// Source is the package that it is generated from.
	Source string
	Schema map[string]any
	// Status adds one with conditions, as a subresource.
	Status bool
}

// CRDOf is the CustomResourceDefinition of a resource, marked as generated.
func CRDOf(r Resource) ([]byte, error) {
	if r.Status {
		r.Schema = withStatus(r.Schema)
	}
	properties := r.Schema["properties"].(map[string]any)
	properties["apiVersion"].(map[string]any)["description"] = "Always " + APIVersion
	properties["kind"].(map[string]any)["description"] = "Always " + r.Kind
	version := map[string]any{
		"name": Version, "served": true, "storage": true,
		"schema": map[string]any{"openAPIV3Schema": r.Schema},
	}
	if r.Status {
		version["subresources"] = map[string]any{"status": map[string]any{}}
		version["additionalPrinterColumns"] = []any{
			map[string]any{"name": "Ready", "type": "string", "jsonPath": `.status.conditions[?(@.type=="Ready")].status`},
			map[string]any{"name": "Reason", "type": "string", "jsonPath": `.status.conditions[?(@.type=="Ready")].message`},
		}
	}
	resource := map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1",
		"kind":       "CustomResourceDefinition",
		"metadata":   map[string]any{"name": r.Plural + "." + Group},
		"spec": map[string]any{
			"group":    Group,
			"names":    map[string]any{"kind": r.Kind, "listKind": r.Kind + "List", "plural": r.Plural, "singular": strings.ToLower(r.Kind)},
			"scope":    "Namespaced",
			"versions": []any{version},
		},
	}
	data, err := yaml.Marshal(resource)
	if err != nil {
		return nil, fmt.Errorf("encode %s CRD: %w", r.Kind, err)
	}
	return append([]byte("# Generated by `task generate` from "+r.Source+"; do not edit.\n"), data...), nil
}
