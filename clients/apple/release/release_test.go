package release_test

import (
	"os/exec"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestAppleRelease(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "Apple release") }

func next(kind string, tags ...string) (string, error) {
	cmd := exec.Command("bash", "next-version.sh", kind)
	cmd.Stdin = strings.NewReader(strings.Join(tags, "\n") + "\n")
	output, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(output)), err
}

var _ = DescribeTable("the next version of the apps",
	func(kind, want string, tags ...string) { Expect(next(kind, tags...)).To(Equal(want)) },
	Entry("starts with a pre-release", "pre-release", "apple-v0.1.0-rc.1"),
	Entry("starts with a full release", "full release", "apple-v0.1.0"),
	Entry("counts pre-releases as numbers", "pre-release", "apple-v0.1.0-rc.11", "apple-v0.1.0-rc.10", "apple-v0.1.0-rc.9"),
	Entry("releases what was tried", "full release", "apple-v0.1.0", "apple-v0.1.0-rc.1", "apple-v0.1.0-rc.2"),
	Entry("tries the version after a release", "pre-release", "apple-v0.1.1-rc.1", "apple-v0.1.0-rc.2", "apple-v0.1.0"),
	Entry("releases again without trying", "full release", "apple-v0.1.10", "apple-v0.1.9", "apple-v0.1.8-rc.4"),
	Entry("follows a version that somebody chose", "pre-release", "apple-v1.0.0-rc.2", "apple-v0.9.9", "apple-v1.0.0-rc.1"),
	Entry("ignores telltale's own versions", "full release", "apple-v0.1.0", "v3.0.0", "sdk/v3.0.0", "apple-v2", "agents-v9.0.0"),
)

var _ = It("refuses another kind of release", func() {
	output, err := next("release")
	Expect(err).To(HaveOccurred())
	Expect(output).To(ContainSubstring("pre-release"))
})
