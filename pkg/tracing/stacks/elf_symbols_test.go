package stacks_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/flanksource/telltale/pkg/tracing/stacks"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// buildELF builds a linux program that prints text, and opens it.
func buildELF(text string, flags ...string) *os.File {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	Expect(os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() { println(\""+text+"\") }\n"), 0o600)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module elf\n\ngo 1.25\n"), 0o600)).To(Succeed())
	path := filepath.Join(dir, "elf")
	build := exec.Command("go", append(append([]string{"build"}, flags...), "-o", path, ".")...)
	build.Dir, build.Env = dir, append(os.Environ(), "GOWORK=off", "GOOS=linux", "GOARCH=arm64", "CGO_ENABLED=0")
	output, err := build.CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), string(output))
	file, err := os.Open(path)
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(file.Close)
	return file
}

var _ = Describe("the function table of a linux binary", func() {
	DescribeTable("is read from a stripped one", func(mode string) {
		symbols, err := stacks.ReadELFGoSymbols(buildELF("one", "-buildmode="+mode, "-ldflags=-s -w"))
		Expect(err).NotTo(HaveOccurred())
		Expect(symbols.Name(stacks.NativeFrame{Address: 7}, 1<<40, true)).To(Equal(stacks.NativeFrame{Address: 7}), "an address of no code keeps no name")
	}, Entry("at a fixed address", "exe"), Entry("position independent", "pie"))

	It("is refused of a file of another kind", func() {
		_, err := stacks.ReadELFGoSymbols(sourceFile())
		Expect(err).To(HaveOccurred())
	})
})

func sourceFile() *os.File {
	file, err := os.Open("elf_symbols_test.go")
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(file.Close)
	return file
}

var _ = Describe("SameBuild", func() {
	It("tells a build from another by its ID", func() {
		one, two := buildELF("one"), buildELF("two")
		Expect(stacks.SameBuild(one, one.Name())).To(Succeed())
		Expect(errors.Is(stacks.SameBuild(one, two.Name()), stacks.ErrBinaryChanged)).To(BeTrue())
	})
})
