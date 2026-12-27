package server

import (
	"encoding/json"

	"github.com/flanksource/clicky/rpc"
)

func traceStartOpenAPI(schema *rpc.OpenAPISchema) (*rpc.OpenAPISchema, error) {
	data, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	projectOpenAPI30(document)
	return &rpc.OpenAPISchema{Extensions: document}, nil
}

// OpenAPI 3.0 expresses each conditional as an implication using anyOf and not.
func projectOpenAPI30(schema map[string]any) {
	addConjunct := func(clause map[string]any) {
		allOf, _ := schema["allOf"].([]any)
		schema["allOf"] = append(allOf, clause)
	}
	if value, ok := schema["const"]; ok {
		enum := []any{value}
		if _, hasEnum := schema["enum"]; hasEnum {
			addConjunct(map[string]any{"enum": enum})
		} else {
			schema["enum"] = enum
		}
		delete(schema, "const")
	}
	if condition, ok := schema["if"].(map[string]any); ok {
		if then, exists := schema["then"]; exists {
			addConjunct(map[string]any{"anyOf": []any{map[string]any{"not": condition}, then}})
		}
		if otherwise, exists := schema["else"]; exists {
			addConjunct(map[string]any{"anyOf": []any{condition, otherwise}})
		}
		delete(schema, "if")
		delete(schema, "then")
		delete(schema, "else")
	}
	properties, _ := schema["properties"].(map[string]any)
	for _, field := range properties {
		if node, ok := field.(map[string]any); ok {
			projectOpenAPI30(node)
		}
	}
	for _, key := range []string{"items", "additionalProperties", "not"} {
		if node, ok := schema[key].(map[string]any); ok {
			projectOpenAPI30(node)
		}
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf"} {
		nodes, _ := schema[key].([]any)
		for _, node := range nodes {
			if child, ok := node.(map[string]any); ok {
				projectOpenAPI30(child)
			}
		}
	}
}
