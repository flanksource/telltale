package main

import (
	"runtime/debug"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestTelltale(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "Telltale command") }

var _ = DescribeTable("the reported version",
	func(linked, module, reported string) {
		Expect(releaseVersion(linked, &debug.BuildInfo{Main: debug.Module{Version: module}})).To(Equal(reported))
	},
	Entry("is what the linker set", "v0.0.2", "v0.0.1", "v0.0.2"),
	Entry("is the release that go install installed", "dev", "v0.0.1", "v0.0.1"),
	Entry("is dev in a checkout", "dev", "(devel)", "dev"),
	Entry("is dev between releases", "dev", "v0.0.2-0.20261224070000-39d1ad0a19fa", "dev"),
	Entry("is dev with local changes", "dev", "v0.0.1+dirty", "dev"),
)
