package cli

import (
	"github.com/flanksource/telltale/pkg/tracing/spans"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"
)

var _ = Describe("spans host seam arguments", func() {
	It("separates index following from output following and preserves structured search", func() {
		command := &cobra.Command{Use: "test"}
		var run runFlags
		run.bind(command, false)
		schema, err := spans.NewKind(nil).Schema()
		Expect(err).NotTo(HaveOccurred())
		params, err := bindParamFlags(command.Flags(), schema, paramFlagOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(command.ParseFlags([]string{"--seam", "host", "--opensearch-connection", "traces", "--follow", "--opensearch-follow-index", "--opensearch-search", `{"sort":[{"field":"@timestamp","order":"desc"}]}`})).To(Succeed())
		raw, err := params.params()
		Expect(err).NotTo(HaveOccurred())
		Expect(raw).To(MatchJSON(`{"target":{"seam":"host"},"opensearch":{"connection":"traces","followIndex":true,"search":{"sort":[{"field":"@timestamp","order":"desc"}]}}}`))
	})
})
