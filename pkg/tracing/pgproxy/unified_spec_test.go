package pgproxy

import (
	"encoding/json"

	"github.com/flanksource/telltale/pkg/tracing/target"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("unified SQL kind", func() {
	It("accepts self and proxy parameters through one kind", func() {
		kind := UnifiedKind(nil)
		seams, _ := kind.TargetSeams()
		Expect(seams).To(ContainElements(target.Self, target.Agent, target.Proxy))
		Expect(kind.ValidateParams(json.RawMessage(`{"target":{"seam":"self"},"connections":["self"]}`))).To(Succeed())
		Expect(kind.ValidateParams(json.RawMessage(`{"target":{"seam":"proxy"},"dsn":"postgres://localhost/db"}`))).To(Succeed())
	})
	DescribeTable("observes the seam's default connections when a capture names none",
		func(params UnifiedParams, connections []string) {
			Expect(params.Validate()).To(Succeed())
			Expect(params.sqlParams().Connections).To(Equal(connections))
		},
		Entry("telltale's own database in telltale", UnifiedParams{Params: Params{Target: target.Target{Seam: target.Self}}}, []string{"self"}),
		Entry("every connection and its own database in an attached process", UnifiedParams{Params: Params{Target: target.Target{Seam: target.Agent, PID: 4242}}}, []string{"*", "self"}),
		Entry("every connection and its own database in an attached process, for an empty list", UnifiedParams{Params: Params{Target: target.Target{Seam: target.Agent, Agent: "orders"}}, Connections: []string{}}, []string{"*", "self"}),
		Entry("only the connections it names in an attached process", UnifiedParams{Params: Params{Target: target.Target{Seam: target.Agent, PID: 4242}}, Connections: []string{"orders-db"}}, []string{"orders-db"}),
	)
	It("marks the params only the proxy seam reads with that seam, and leaves the shared ones unmarked", func() {
		schema, err := UnifiedKind(nil).Schema()
		Expect(err).NotTo(HaveOccurred())
		for _, name := range []string{"dsn", "env", "params", "connection", "maxStatements", "listen", "export"} {
			Expect(schema.Properties[name].Extensions).To(HaveKeyWithValue("x-telltale-seams", []target.Seam{target.Proxy}), name)
		}
		for _, name := range []string{"connections", "minDuration", "target"} {
			Expect(schema.Properties[name].Extensions["x-telltale-seams"]).NotTo(Equal([]target.Seam{target.Proxy}), name)
		}
	})
	It("arms the pg_proxy preset only on the proxy seam, with the proxy defaults and no connections", func() {
		preset := UnifiedKind(nil).Preset(ProxyPreset())
		seams, defaultSeam := preset.TargetSeams()
		Expect(seams).To(Equal([]target.Seam{target.Proxy}))
		Expect(defaultSeam).To(Equal(target.Proxy))
		schema, err := preset.Schema()
		Expect(err).NotTo(HaveOccurred())
		Expect(schema.Properties["connection"].Default).To(Equal(defaultConnection))
		Expect(schema.Properties["connections"].Default).To(BeNil())
		Expect(preset.ValidateParams(json.RawMessage(`{"dsn":"postgres://localhost/db"}`))).To(Succeed())
		Expect(preset.ValidateParams(json.RawMessage(`{"target":{"seam":"self"}}`))).To(MatchError(ContainSubstring("arms seam")))
	})
})
