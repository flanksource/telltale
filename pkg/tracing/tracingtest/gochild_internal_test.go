package tracingtest

import (
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestTracingTest(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Tracing test helpers")
}

var _ = Describe("the build of the Go child", func() {
	It("uses the user's caches, also in a suite that has moved telltale's", func() {
		before := os.Environ()
		moved := GinkgoT().TempDir()
		GinkgoT().Setenv("XDG_CACHE_HOME", moved)
		Expect(buildEnvironment()).To(ConsistOf(before))
		Expect(GoChildBinary(GinkgoT().TempDir())).To(BeAnExistingFile())
		Expect(os.ReadDir(moved)).To(BeEmpty(), "a tool of the build keeps its state there")
	})
})
