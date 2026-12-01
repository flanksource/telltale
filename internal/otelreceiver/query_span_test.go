package otelreceiver

import (
	"encoding/json"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("received span OTLP metadata", func() {
	It("lifts the IDs, scope, flags and timestamps to one flat object without the attributes the span already carries", func() {
		request := exampleRequest()
		native := request.Traces().ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
		converted, err := normalize(request, DefaultOptions())
		Expect(err).NotTo(HaveOccurred())
		span, err := QuerySpan(converted.Spans[0], true)
		Expect(err).NotTo(HaveOccurred())
		Expect(span.Scope).To(Equal("example-instrumentation"))
		withoutOTLP, err := QuerySpan(converted.Spans[0], false)
		Expect(err).NotTo(HaveOccurred())
		Expect([]any{withoutOTLP.Scope, withoutOTLP.OTLP}).To(Equal([]any{"example-instrumentation", json.RawMessage(nil)}))

		var metadata map[string]any
		Expect(json.Unmarshal(span.OTLP, &metadata)).To(Succeed())
		Expect(metadata).To(HaveKeyWithValue("events", ConsistOf(SatisfyAll(HaveKeyWithValue("name", "charged"), HaveKey("attributes")))))
		Expect(metadata).To(HaveKeyWithValue("links", ConsistOf(SatisfyAll(HaveKeyWithValue("traceId", "03000000000000000000000000000000"), HaveKeyWithValue("spanId", "0400000000000000"), HaveKey("attributes")))))
		delete(metadata, "events")
		delete(metadata, "links")
		Expect(metadata).To(Equal(map[string]any{
			"traceId":                "01000000000000000000000000000000",
			"spanId":                 "0200000000000000",
			"flags":                  float64(1),
			"traceState":             "example=value",
			"startTimeUnixNano":      fmt.Sprint(uint64(native.StartTimestamp())),
			"endTimeUnixNano":        fmt.Sprint(uint64(native.EndTimestamp())),
			"droppedAttributesCount": float64(3),
			"scope.name":             "example-instrumentation",
			"scope.version":          "1.0",
			"scope.attributes":       map[string]any{"enabled": true},
			"resource.schemaUrl":     "https://opentelemetry.io/schemas/1.26.0",
		}))
	})
})
