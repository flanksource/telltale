package cli

import (
	"github.com/flanksource/clicky"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Clicky keeps the output format in a variable of the process, which every command shares.
var _ = Describe("the output format of a spec", Ordered, func() {
	It("can be JSON", func() {
		root := NewRoot("dev")
		root.SetArgs([]string{"policies", "list", "--json"})
		Expect(root.Execute()).To(Succeed())
	})

	It("does not reach the next one", func() {
		Expect(clicky.Flags.ResolveFormat()).NotTo(Equal("json"))
	})
})
