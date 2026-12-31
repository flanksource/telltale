package gooverlay

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestGoOverlay(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "Go overlay") }

var _ = Describe("finding a go run", func() {
	DescribeTable("adds its flag where go accepts it",
		func(command []string, flags int, chdir []string, test bool) {
			found, ok := parse(command)
			Expect(ok).To(BeTrue())
			Expect(found).To(Equal(invocation{flags: flags, chdir: chdir, test: test}))
		},
		Entry("go run", []string{"go", "run", ".", "serve"}, 2, nil, false),
		Entry("a named go", []string{"/usr/local/go/bin/go", "test", "./..."}, 2, nil, true),
		Entry("-C before", []string{"go", "-C", "app", "run", "."}, 4, []string{"-C", "app"}, false),
		Entry("-C after, which must stay first", []string{"go", "run", "-C=app", "."}, 3, []string{"-C=app"}, false),
		Entry("go test with -C", []string{"go", "-C", "app", "test", "."}, 4, []string{"-C", "app"}, true),
	)
	DescribeTable("leaves other commands alone",
		func(command ...string) { Expect(Runs(command)).To(BeFalse()) },
		Entry("a build", "go", "build", "."),
		Entry("go alone", "go"),
		Entry("another program", "gopher", "run", "."),
		Entry("a shell", "sh", "-c", "go run ."),
	)
})

var _ = Describe("selecting the installed Go toolchain", func() {
	It("accepts an explicit later PATH entry but rejects an unlisted alias to it", func() {
		goTool, err := exec.LookPath("go")
		Expect(err).NotTo(HaveOccurred())
		dir := GinkgoT().TempDir()
		candidate := filepath.Join(dir, "go")
		Expect(os.Symlink(goTool, candidate)).To(Succeed())
		GinkgoT().Setenv("PATH", filepath.Dir(goTool)+string(os.PathListSeparator)+dir)
		Expect(installedGo(candidate)).To(Equal(candidate))

		alias := filepath.Join(GinkgoT().TempDir(), "go")
		Expect(os.Symlink(candidate, alias)).To(Succeed())
		_, err = installedGo(alias)
		Expect(err).To(MatchError(ErrToolchain))
	})

	It("rejects an unlisted path without querying whether it exists", func() {
		_, err := installedGo(filepath.Join(GinkgoT().TempDir(), "go"))
		Expect(err).To(MatchError(ErrToolchain))
	})
})

var _ = Describe("a command that cannot be overlaid", func() {
	It("refuses a program named go outside the installed toolchains before probing it", func() {
		dir := GinkgoT().TempDir()
		program := filepath.Join(dir, "go")
		other, err := exec.LookPath("true")
		Expect(err).NotTo(HaveOccurred())
		Expect(os.Symlink(other, program)).To(Succeed())
		_, err = Prepare(context.Background(), Options{Command: []string{program, "run", "."}, Cache: dir})
		Expect(err).To(MatchError(ContainSubstring("Go installation on PATH")))
	})
	It("is refused when it has its own overlay", func() {
		_, err := Prepare(context.Background(), Options{Command: []string{"go", "run", "-overlay", "mine.json", "."}, Cache: GinkgoT().TempDir()})
		Expect(err).To(MatchError(ContainSubstring("already has an -overlay")))
	})
	It("is refused when os/exec is not the one the patch knows", func() {
		_, err := patch("package exec\n")
		Expect(err).To(MatchError(ContainSubstring("want one")))
	})
	DescribeTable("tells a toolchain in the module cache", func(path string, want bool) {
		Expect(within(path, "/go/pkg/mod")).To(Equal(want))
	},
		Entry("downloaded", "/go/pkg/mod/golang.org/toolchain@v0.0.1", true),
		Entry("installed", "/usr/local/go", false),
		Entry("beside it", "/go/pkg/modern", false),
	)
})
