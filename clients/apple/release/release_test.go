package release_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

var _ = Describe("the Homebrew formula", func() {
	const version = "v1.2.3"
	platforms := []string{"darwin_arm64", "darwin_amd64", "linux_arm64", "linux_amd64"}
	sums := func(of ...string) string {
		GinkgoHelper()
		var text strings.Builder
		for i, platform := range of {
			text.WriteString(strings.Repeat(strconv.Itoa(i+1), 64) + "  telltale_" + platform + ".tar.gz\n")
		}
		path := filepath.Join(GinkgoT().TempDir(), "checksums.txt")
		Expect(os.WriteFile(path, []byte(text.String()), 0o600)).To(Succeed())
		return path
	}
	formula := func(version, checksums string) (string, error) {
		output, err := exec.Command("bash", "../../../hack/homebrew-formula.sh", version, checksums).CombinedOutput()
		return string(output), err
	}

	It("has each archive of the release with its own checksum", func() {
		text, err := formula(version, sums(platforms...))
		Expect(err).NotTo(HaveOccurred(), text)
		for i, platform := range platforms {
			Expect(text).To(MatchRegexp(`url "https://github.com/flanksource/telltale/releases/download/v1\.2\.3/telltale_` + platform + `\.tar\.gz"\n\s+sha256 "` + strings.Repeat(strconv.Itoa(i+1), 64) + `"`))
		}
		Expect(text).To(ContainSubstring(`version "1.2.3"`))
	})

	DescribeTable("is not made of something else", func(version, want string, of []string) {
		text, err := formula(version, sums(of...))
		Expect(err).To(HaveOccurred())
		Expect(text).To(And(ContainSubstring(want), Not(ContainSubstring("class Telltale"))))
	},
		Entry("a pre-release", "v1.2.3-rc.1", "not the version of a release", platforms),
		Entry("a release that lacks an archive", version, "no single checksum of telltale_linux_amd64", platforms[:3]),
		Entry("a release with two of the same", version, "no single checksum of telltale_darwin_arm64", append([]string{"darwin_arm64"}, platforms...)),
	)
})
