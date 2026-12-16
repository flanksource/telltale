package otelreceiver

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/flanksource/commons-db/query/tracequery"
	sdk "github.com/flanksource/telltale/sdk"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
)

// QuerySpan is the query view of a stored span, whichever source recorded it.
// A received span's attributes, resource and instrumentation scope come from
// its native OTLP request, which keeps them exact, and withOTLP adds the rest of
// that request's metadata. The searched spans and the summaries kept at ingest
// are both built from it, so they agree.
func QuerySpan(span sdk.Span, withOTLP bool) (tracequery.Span, error) {
	result := tracequery.Span{
		TraceID: span.TraceID, SpanID: span.SpanID, ParentID: span.ParentID, Service: span.Service, Operation: span.Operation,
		Kind: span.Kind, StartedAt: span.StartedAt, DurationMs: span.DurationMs, Status: span.Status,
		Attributes: span.Attributes, Resource: span.Resource,
	}
	if span.Native == "" {
		return result, nil
	}
	request, err := nativeRequest(span)
	if err != nil {
		return tracequery.Span{}, err
	}
	resource := request.Traces().ResourceSpans().At(0)
	scope := resource.ScopeSpans().At(0)
	result.Resource = resource.Resource().Attributes().AsRaw()
	result.Attributes = scope.Spans().At(0).Attributes().AsRaw()
	result.Scope = scope.Scope().Name()
	if withOTLP {
		if result.OTLP, err = nativeMetadata(request); err != nil {
			return tracequery.Span{}, err
		}
	}
	return result, nil
}

// nativeMetadata is the OTLP metadata of a received span as one flat object:
// its IDs, flags, trace state, exact timestamps, scope, schema URLs, events and
// links. The span and resource attributes, name, kind and status code are left
// out because the query view already carries them; empty values are omitted.
func nativeMetadata(request ptraceotlp.ExportRequest) (json.RawMessage, error) {
	resource := request.Traces().ResourceSpans().At(0)
	scope := resource.ScopeSpans().At(0)
	span := scope.Spans().At(0)
	metadata := map[string]any{}
	for key, value := range map[string]any{
		"traceId": span.TraceID().String(), "spanId": span.SpanID().String(), "parentSpanId": span.ParentSpanID().String(),
		"flags": span.Flags(), "traceState": span.TraceState().AsRaw(),
		"startTimeUnixNano": nanos(span.StartTimestamp()), "endTimeUnixNano": nanos(span.EndTimestamp()),
		"status.message": span.Status().Message(), "droppedAttributesCount": span.DroppedAttributesCount(),
		"droppedEventsCount": span.DroppedEventsCount(), "droppedLinksCount": span.DroppedLinksCount(),
		"scope.name": scope.Scope().Name(), "scope.version": scope.Scope().Version(), "scope.attributes": scope.Scope().Attributes().AsRaw(),
		"scope.schemaUrl": scope.SchemaUrl(), "resource.schemaUrl": resource.SchemaUrl(),
		"events": spanEvents(span.Events()), "links": spanLinks(span.Links()),
	} {
		if present(value) {
			metadata[key] = value
		}
	}
	return json.Marshal(metadata)
}

func present(value any) bool {
	switch v := reflect.ValueOf(value); v.Kind() {
	case reflect.Map, reflect.Slice:
		return v.Len() > 0
	default:
		return !v.IsZero()
	}
}

// nanos keeps a timestamp exact for JSON readers whose numbers are doubles, as OTLP/JSON does.
func nanos(t pcommon.Timestamp) string {
	if t == 0 {
		return ""
	}
	return fmt.Sprint(uint64(t))
}

func spanEvents(events ptrace.SpanEventSlice) []map[string]any {
	result := make([]map[string]any, 0, events.Len())
	for i := range events.Len() {
		event := events.At(i)
		result = append(result, map[string]any{"name": event.Name(), "timeUnixNano": nanos(event.Timestamp()), "attributes": event.Attributes().AsRaw()})
	}
	return result
}

func spanLinks(links ptrace.SpanLinkSlice) []map[string]any {
	result := make([]map[string]any, 0, links.Len())
	for i := range links.Len() {
		link := links.At(i)
		result = append(result, map[string]any{"traceId": link.TraceID().String(), "spanId": link.SpanID().String(), "traceState": link.TraceState().AsRaw(), "attributes": link.Attributes().AsRaw()})
	}
	return result
}
