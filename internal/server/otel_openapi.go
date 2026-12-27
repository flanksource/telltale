package server

import (
	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/telltale/internal/tracequery"
)

func addOtelPaths(spec *rpc.OpenAPISpec) {
	if spec.Paths == nil {
		spec.Paths = map[string]rpc.OpenAPIPath{}
	}
	for suffix, response := range map[string]*rpc.OpenAPISchema{"": rpc.SchemaForStruct(tracequery.SearchResult{}), "/trace/{id}": rpc.SchemaForStruct(tracequery.Detail{}), "/sources": {Type: "array", Items: rpc.SchemaForStruct(tracequery.Source{})}, "/form": {Type: "object"}} {
		op := rpc.OpenAPIOperation{Summary: "OpenTelemetry trace search " + suffix, Tags: []string{"OpenTelemetry"}, Responses: map[string]rpc.OpenAPIResponse{"200": {Description: "Trace result", Content: map[string]rpc.OpenAPIMediaType{"application/json": {Schema: response}}}, "400": {Description: "Invalid search or unavailable source"}, "404": {Description: "Trace not found"}}}
		if suffix == "" || suffix == "/trace/{id}" {
			op.Parameters = tracequery.QueryParameters(suffix == "")
			for i := range op.Parameters {
				op.Parameters[i].Required = op.Parameters[i].Name == "source"
			}
		}
		if suffix == "/trace/{id}" {
			response.Properties["spans"].Items.Properties["otlp"] = &rpc.OpenAPISchema{Type: "object", Description: "Redacted native OTLP metadata of this span as one flat object: traceId, spanId, parentSpanId, flags, traceState, start/endTimeUnixNano, status.message, dropped counts, scope.name/version/attributes/schemaUrl, resource.schemaUrl, events and links; empty values are omitted"}
			for _, field := range []string{"attributes", "resource"} {
				response.Properties["spans"].Items.Properties[field].AdditionalProperties = &rpc.OpenAPISchema{}
			}
			op.Parameters = append(op.Parameters, rpc.OpenAPIParameter{Name: "id", In: "path", Required: true, Schema: &rpc.OpenAPISchema{Type: "string"}})
		}
		spec.Paths[otelPath+suffix] = rpc.OpenAPIPath{"get": op}
	}
}
