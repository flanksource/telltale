package server

import (
	"github.com/flanksource/clicky/rpc"
	"github.com/flanksource/telltale/pkg/tracing/groups"
)

func addTopPaths(spec *rpc.OpenAPISpec) {
	if spec.Paths == nil {
		spec.Paths = map[string]rpc.OpenAPIPath{}
	}
	paths := []struct {
		path, summary string
		schema        *rpc.OpenAPISchema
		filters       []rpc.OpenAPIParameter
	}{
		{TopMount, "Read live host process groups", rpc.SchemaForStruct(TopFrame{}), nil},
		{TopProcessesPath, "Read live processes matching exactly one filter", rpc.SchemaForStruct(TopProcesses{}), []rpc.OpenAPIParameter{
			{Name: "name", In: "query", Schema: &rpc.OpenAPISchema{Type: "string"}},
			{Name: "pid", In: "query", Schema: &rpc.OpenAPISchema{Type: "integer"}},
			{Name: "q", In: "query", Schema: &rpc.OpenAPISchema{Type: "string"}},
		}},
		{TopFacetsPath, "Read a process's context and environment, a page of one facet's descriptors, or follow its descriptors as reset, page and delta frames", rpc.SchemaForStruct(groups.FacetsHeader{}), []rpc.OpenAPIParameter{
			{Name: "pid", In: "query", Required: true, Schema: &rpc.OpenAPISchema{Type: "integer"}},
			{Name: "facet", In: "query", Description: "Answer a page (groups.FacetPage) of this facet's descriptors: openFiles, sockets, ports or connections", Schema: &rpc.OpenAPISchema{Type: "string"}},
			{Name: "offset", In: "query", Description: "First descriptor of the page", Schema: &rpc.OpenAPISchema{Type: "integer"}},
			{Name: "limit", In: "query", Description: "Descriptors in the page, 1000 by default and at most 10000", Schema: &rpc.OpenAPISchema{Type: "integer"}},
			{Name: "once", In: "query", Description: "With follow=1, end the stream after the first whole reading", Schema: &rpc.OpenAPISchema{Type: "boolean"}},
		}},
	}
	for _, path := range paths {
		spec.Paths[path.path] = rpc.OpenAPIPath{"get": {
			Summary:     path.summary,
			Description: "Samples on demand when the shared rolling CPU budget permits. Streaming clients share samples.",
			Tags:        []string{"Top"},
			Parameters: append(path.filters,
				followParam(), rpc.OpenAPIParameter{Name: "everyMs", In: "query", Description: "Minimum gap between SSE updates", Schema: &rpc.OpenAPISchema{Type: "integer"}},
				rpc.OpenAPIParameter{Name: "all", In: "query", Description: "Include processes outside tool groups", Schema: &rpc.OpenAPISchema{Type: "boolean"}},
				rpc.OpenAPIParameter{Name: "net", In: "query", Description: "Sample network counters for active flows on macOS", Schema: &rpc.OpenAPISchema{Type: "boolean"}}),
			Responses: map[string]rpc.OpenAPIResponse{
				"200": {Description: "Latest sample or stream of samples", Content: map[string]rpc.OpenAPIMediaType{"application/json": {Schema: path.schema}, "text/event-stream": eventStream("Latest frames, replacing the previous frame.")}},
				"400": {Description: "Invalid query"},
				"501": {Description: "Network sampling is unavailable on this platform"},
			},
		}}
	}
}
