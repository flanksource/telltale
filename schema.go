package telltale

import (
	"fmt"
	"maps"
	"slices"

	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/telltale/pkg/traces"
	"github.com/flanksource/telltale/pkg/tracing/httpproxy"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

// ArmableKinds are the registered kinds the start form offers
// (traces.Registration.Armable), sorted by name. A start request may arm any
// registered kind; these are the ones its form shows.
func ArmableKinds() []traces.Registration {
	var armable []traces.Registration
	for _, registration := range traces.Registrations() {
		if registration.Armable {
			armable = append(armable, registration)
		}
	}
	return armable
}

// StartSchema is the JSON schema of a StartRequest, the form a client renders
// to start a run, and the values it starts from: each armable kind's params
// shown once the kind is enabled, HTTP proxy enabled as `trace run` arms it.
func StartSchema() (*rpc.OpenAPISchema, map[string]any, error) {
	kinds, err := traces.Kinds()
	if err != nil {
		return nil, nil, err
	}
	captures := &rpc.OpenAPISchema{Type: "object", Title: "Captures", Properties: map[string]*rpc.OpenAPISchema{}}
	captureDefaults := map[string]any{}
	for order, registration := range ArmableKinds() {
		kind := registration.Name
		plugin, err := traces.Lookup(kinds, kind)
		if err != nil {
			return nil, nil, err
		}
		params, err := plugin.Schema()
		if err != nil {
			return nil, nil, fmt.Errorf("trace kind %q: %w", kind, err)
		}
		describeStartTarget(params, registration)
		startSeam := registration.DefaultSeam
		if slices.Contains(registration.Seams, target.Proxy) {
			startSeam = target.Proxy
		}
		defaults := map[string]any{enabledKey: kind == httpproxy.Kind}
		for name, property := range params.Properties {
			seams, _ := property.Extensions["x-telltale-seams"].([]target.Seam)
			if property.Default != nil && (len(seams) == 0 || slices.Contains(seams, startSeam)) {
				defaults[name] = property.Default
			}
		}
		if startSeam == target.Proxy && len(registration.Seams) > 1 {
			defaults["target"] = map[string]any{"seam": target.Proxy}
		}
		scopeStartArguments(params, registration)
		captures.Properties[kind] = captureSchema(registration, order, params)
		captureDefaults[kind] = defaults
	}
	schema := &rpc.OpenAPISchema{
		Type: "object",
		Properties: map[string]*rpc.OpenAPISchema{
			"definition": {Type: "string", Title: "Definition", Description: "Start a saved definition"},
			"pid":        {Type: "integer", Title: "PID", Description: "Attach to a local running process instead of a command"},
			"duration":   {Type: "string", Title: "Duration", Description: "Stop after this duration, e.g. 30s"},
			"every":      {Type: "string", Title: "Checkpoint interval", Description: "Read checkpoints at this interval, e.g. 10s"},
			"command": {
				Type: "string", Title: "Command", Format: "textarea",
				Description: "Run with sh -c in the server's working directory",
				Extensions:  map[string]any{"x-clicky-order": 0},
			},
			"tree":   withOrder(treeSchema(), 1),
			"traces": withOrder(captures, 2),
		},
	}
	return schema, map[string]any{"command": "", "tree": map[string]any{"facets": false}, "traces": captureDefaults}, nil
}

func describeStartTarget(params *rpc.OpenAPISchema, registration traces.Registration) {
	selection := params.Properties["target"]
	if selection == nil {
		return
	}
	delete(selection.Properties, "pid")
	seams := make([]any, 0, len(registration.Seams))
	for _, seam := range registration.Seams {
		seams = append(seams, seam)
	}
	selection.Properties["seam"].Enum = seams
	agentID, selector := agentTargetChoices()
	waiting := map[string]any{"required": []string{"wait"}, "properties": map[string]any{"wait": map[string]any{"const": true}}}
	selection.Extensions = maps.Clone(selection.Extensions)
	if selection.Extensions == nil {
		selection.Extensions = map[string]any{}
	}
	rules := []any{
		map[string]any{"not": map[string]any{"required": []string{"pid"}}},
		map[string]any{"not": map[string]any{"allOf": []any{agentID, selector}}},
		map[string]any{"if": waiting, "then": selector},
		map[string]any{
			"if": map[string]any{"required": []string{"selector"}},
			"else": map[string]any{"properties": map[string]any{
				"wait": hiddenTargetField(selection.Properties["wait"]),
			}},
		},
	}
	if slices.Contains(registration.Seams, target.Agent) {
		rules = append(rules, map[string]any{
			"if": map[string]any{
				"required": []string{"seam"}, "properties": map[string]any{"seam": map[string]any{"const": target.Agent}},
			},
			"then": map[string]any{"anyOf": []any{agentID, selector}},
		})
	}
	nonAgent := slices.DeleteFunc(slices.Clone(registration.Seams), func(seam target.Seam) bool { return seam == target.Agent })
	if len(nonAgent) > 0 {
		fields := make(map[string]*rpc.OpenAPISchema, 4)
		for _, name := range []string{"agent", "selector", "wait", "allowMutation"} {
			fields[name] = hiddenTargetField(selection.Properties[name])
		}
		inactive := map[string]any{
			"properties": fields,
			"not":        map[string]any{"anyOf": []any{agentID, selector, waiting}},
		}
		if slices.Contains(registration.Seams, target.Agent) {
			rules = append(rules, map[string]any{
				"if": map[string]any{
					"required": []string{"seam"}, "properties": map[string]any{"seam": map[string]any{"enum": nonAgent}},
				},
				"then": inactive,
			})
		} else {
			rules = append(rules, inactive)
		}
	}
	selection.Extensions["allOf"] = rules
	if len(registration.Seams) == 1 && slices.Contains([]target.Seam{target.Self, target.Host, target.Proxy, target.Connection}, registration.Seams[0]) {
		delete(params.Properties, "target")
		if params.Extensions == nil {
			params.Extensions = map[string]any{}
		}
		existing, _ := params.Extensions["allOf"].([]any)
		params.Extensions["allOf"] = append(existing, map[string]any{"not": map[string]any{"required": []string{"target"}, "properties": map[string]any{
			"target": map[string]any{"not": selection},
		}}})
	}
}

func hiddenTargetField(field *rpc.OpenAPISchema) *rpc.OpenAPISchema {
	hidden := *field
	hidden.Extensions = maps.Clone(field.Extensions)
	if hidden.Extensions == nil {
		hidden.Extensions = map[string]any{}
	}
	hidden.Extensions["x-hidden"] = true
	hidden.Default = nil
	return &hidden
}

func agentTargetChoices() (map[string]any, map[string]any) {
	return map[string]any{"required": []string{"agent"}, "properties": map[string]any{"agent": map[string]int{"minLength": 1}}},
		map[string]any{"required": []string{"selector"}, "properties": map[string]any{"selector": map[string]int{"minProperties": 1}}}
}

// scopeStartArguments publishes applicability as JSON Schema conditions, in
// addition to the seam metadata clients can use before they build a request.
func scopeStartArguments(params *rpc.OpenAPISchema, registration traces.Registration) {
	for _, name := range slices.Sorted(maps.Keys(params.Properties)) {
		field := params.Properties[name]
		allowed, _ := field.Extensions["x-telltale-seams"].([]target.Seam)
		denied := slices.DeleteFunc(slices.Clone(registration.Seams), func(seam target.Seam) bool { return slices.Contains(allowed, seam) })
		if len(allowed) == 0 || len(denied) == 0 {
			continue
		}
		if params.Extensions == nil {
			params.Extensions = map[string]any{}
		}
		rules, _ := params.Extensions["allOf"].([]any)
		refused := map[string]any{"required": []string{name}}
		if len(registration.Seams) == 1 {
			delete(params.Properties, name)
			params.Extensions["allOf"] = append(rules, map[string]any{"not": refused})
			continue
		}
		visible := *field
		field.Default = nil
		hidden := *field
		hidden.Extensions = maps.Clone(field.Extensions)
		hidden.Extensions["x-hidden"] = true
		rule := map[string]any{
			"if":   startSeamCondition(map[string]any{"enum": denied}),
			"then": map[string]any{"properties": map[string]any{name: &hidden}},
		}
		if visible.Default != nil {
			rule["else"] = map[string]any{"properties": map[string]any{name: &visible}}
		}
		params.Extensions["allOf"] = append(rules, rule, map[string]any{
			"not": map[string]any{"allOf": []any{refused, map[string]any{"not": startTargetCondition(allowed, registration.DefaultSeam)}}},
		})
	}
	if len(registration.Seams) > 1 && slices.Contains(registration.Seams, target.Connection) && params.Properties["connection"] != nil {
		if params.Extensions == nil {
			params.Extensions = map[string]any{}
		}
		rules, _ := params.Extensions["allOf"].([]any)
		required := map[string]any{"required": []string{"connection"}}
		database := []target.Seam{target.Connection}
		params.Extensions["allOf"] = append(rules,
			map[string]any{"if": startSeamCondition(map[string]any{"enum": database}), "then": required},
			map[string]any{"not": map[string]any{"allOf": []any{startTargetCondition(database, registration.DefaultSeam), map[string]any{"not": required}}}},
		)
	}
}

func startSeamCondition(seam map[string]any) map[string]any {
	return map[string]any{"required": []string{"target"}, "properties": map[string]any{"target": map[string]any{
		"required": []string{"seam"}, "properties": map[string]any{"seam": seam},
	}}}
}

func startTargetCondition(allowed []target.Seam, fallback target.Seam) map[string]any {
	unspecified := map[string]any{"not": startSeamCondition(map[string]any{"minLength": 1})}
	agentID, selector := agentTargetChoices()
	agent := map[string]any{"required": []string{"target"}, "properties": map[string]any{"target": map[string]any{
		"anyOf": []any{agentID, selector},
	}}}
	cases := []any{startSeamCondition(map[string]any{"enum": allowed})}
	if slices.Contains(allowed, target.Agent) {
		cases = append(cases, map[string]any{"allOf": []any{unspecified, agent}})
	}
	if slices.Contains(allowed, fallback) {
		cases = append(cases, map[string]any{"allOf": []any{unspecified, map[string]any{"not": agent}}})
	}
	return map[string]any{"anyOf": cases}
}

// treeSchema is the run-wide process tree's options, reflected from
// traces.TreeOptions as a kind's params are.
func treeSchema() *rpc.OpenAPISchema {
	schema := rpc.SchemaForStruct(traces.TreeOptions{})
	schema.Title = "Process tree"
	schema.Description = "What the run's process tree reads of each process"
	return schema
}

// captureSchema is one armable kind's object: its summary, seams, enabled
// switch and, while it is on, the kind's params.
func captureSchema(registration traces.Registration, order int, params *rpc.OpenAPISchema) *rpc.OpenAPISchema {
	enabled := map[string]any{"required": []string{enabledKey}, "properties": map[string]any{enabledKey: map[string]any{"const": true}}}
	conditions, _ := params.Extensions["allOf"].([]any)
	params.Extensions = maps.Clone(params.Extensions)
	delete(params.Extensions, "allOf")
	rules := []any{map[string]any{"if": enabled, "then": params}}
	for _, condition := range conditions {
		rules = append(rules, map[string]any{"if": enabled, "then": condition})
	}
	item := &rpc.OpenAPISchema{
		Type: "object", Title: "Capture",
		Properties: map[string]*rpc.OpenAPISchema{
			enabledKey: {Type: "boolean", Title: "Enabled", Extensions: map[string]any{"x-clicky-order": -1}},
		},
		Extensions: map[string]any{"allOf": rules},
	}
	return &rpc.OpenAPISchema{
		Title: registration.Title, Description: registration.Summary,
		OneOf: []*rpc.OpenAPISchema{
			item,
			{Type: "array", Title: "Multiple captures", Items: item, Extensions: map[string]any{"minItems": 1}},
		},
		Extensions: map[string]any{
			"x-clicky-order":          order,
			"x-telltale-seams":        slices.Clone(registration.Seams),
			"x-telltale-default-seam": registration.DefaultSeam,
		},
	}
}

func withOrder(schema *rpc.OpenAPISchema, order int) *rpc.OpenAPISchema {
	if schema.Extensions == nil {
		schema.Extensions = map[string]any{}
	}
	schema.Extensions["x-clicky-order"] = order
	return schema
}
