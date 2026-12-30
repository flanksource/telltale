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

// script runs one of the installer, with stand-ins for the programs that it asks.
func script(path, volume string, stubs map[string]string) string {
	GinkgoHelper()
	folder := GinkgoT().TempDir()
	for name, text := range stubs {
		Expect(os.WriteFile(filepath.Join(folder, name), []byte("#!/bin/bash\n"+text+"\n"), 0o700)).To(Succeed())
	}
	cmd := exec.Command("bash", path, "the.pkg", "/", volume)
	cmd.Env = []string{"PATH=" + folder + ":/usr/bin:/bin"}
	output, err := cmd.CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), string(output))
	return string(output)
}

var _ = Describe("the commands that the installer links", func() {
	const inApp = "/Applications/Telltale vault.app/Contents/MacOS/"
	var volume, bin string
	BeforeEach(func() {
		volume = GinkgoT().TempDir()
		bin = filepath.Join(volume, "usr", "local", "bin")
	})
	// receipt is what macOS knows of the old package, and signed who signed the file there.
	install := func(receipt, signed string) string {
		GinkgoHelper()
		return script("pkg/app/postinstall", volume, map[string]string{
			"pkgutil":  `case "$*" in *--files*) printf '%s\n' "` + receipt + `" ;; esac`,
			"codesign": `echo "Identifier=` + signed + `" >&2`,
		})
	}
	put := func(name string) string {
		GinkgoHelper()
		Expect(os.MkdirAll(bin, 0o755)).To(Succeed())
		path := filepath.Join(bin, name)
		Expect(os.WriteFile(path, []byte("somebody's"), 0o600)).To(Succeed())
		return path
	}

	It("are those in the app, also after a second time", func() {
		for range 2 {
			Expect(install("", "")).To(BeEmpty())
			for _, name := range []string{"telltale", "telltale-enclave"} {
				Expect(os.Readlink(filepath.Join(bin, name))).To(Equal(inApp + name))
			}
		}
	})

	It("take the place of the files that the old package installed", func() {
		path := put("telltale")
		Expect(install("usr/local/bin/telltale", "com.flanksource.telltale")).To(BeEmpty())
		Expect(os.Readlink(path)).To(Equal(inApp + "telltale"))
	})

	DescribeTable("leave a file that is not from us", func(receipt, signed string) {
		path := put("telltale")
		Expect(install(receipt, signed)).To(ContainSubstring(path + " is not from this package"))
		Expect(os.ReadFile(path)).To(BeEquivalentTo("somebody's"))
		Expect(os.Readlink(filepath.Join(bin, "telltale-enclave"))).To(Equal(inApp+"telltale-enclave"), "the other one is free")
	},
		Entry("without the old package", "", "com.flanksource.telltale"),
		Entry("which somebody put over that of the old package", "usr/local/bin/telltale", "a.out"),
	)

	It("leave the link of Homebrew, also a broken one", func() {
		Expect(os.MkdirAll(bin, 0o755)).To(Succeed())
		path := filepath.Join(bin, "telltale")
		Expect(os.Symlink("../Cellar/telltale/1.2.3/bin/telltale", path)).To(Succeed())
		Expect(install("usr/local/bin/telltale", "com.flanksource.telltale")).To(ContainSubstring("stays as it is"))
		Expect(os.Readlink(path)).To(Equal("../Cellar/telltale/1.2.3/bin/telltale"))
	})
})

var _ = Describe("the installer's choice to open the app at login", func() {
	run := func(person, opens string) (output, did string) {
		GinkgoHelper()
		log := filepath.Join(GinkgoT().TempDir(), "did")
		output = script("pkg/login/postinstall", "/", map[string]string{
			"stat": "echo " + person, "id": "echo 501",
			"launchctl": `echo "$*" >> '` + log + `'; case "$*" in *" open "*) ` + opens + ` ;; esac`,
		})
		data, err := os.ReadFile(log)
		if !os.IsNotExist(err) {
			Expect(err).NotTo(HaveOccurred())
		}
		return output, string(data)
	}
	const asAlice = "asuser 501 sudo -H -u alice "

	It("leaves a note for the app in the session of who is logged in, and starts it there", func() {
		output, did := run("alice", "true")
		Expect(output).To(BeEmpty())
		Expect(did).To(Equal(asAlice + "defaults write com.flanksource.telltale.vault InstallerAskedToOpenAtLogin -bool true\n" + asAlice + "open -g -j /Applications/Telltale vault.app\n"))
	})
	It("does not fail the installation when the app does not start", func() {
		output, _ := run("alice", "false")
		Expect(output).To(ContainSubstring("once alice has opened it"))
	})
	DescribeTable("does nothing where nobody is logged in", func(person string) {
		output, did := run(person, "true")
		Expect(output).To(ContainSubstring("nobody is logged in"))
		Expect(did).To(BeEmpty())
	}, Entry(nil, "root"), Entry(nil, "loginwindow"), Entry(nil, "_mbsetupuser"))
})
