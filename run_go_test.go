package telltale_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/flanksource/telltale"
	"github.com/flanksource/telltale/pkg/tracing/target"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const goProgram = `package main

import (
	"fmt"
	"os/exec"
)

func main() {
	_ = exec.Command("sh", "-c", "exit 3").Run()
	_ = exec.Command("true", "https://token@example.com/a").Run()
	_ = exec.Command("telltale-no-such-program").Run()
	fmt.Println("ran")
}
`

// installedGo is a go on the PATH that is not a toolchain in the module cache,
// which go refuses to overlay: go test puts its own, often one of those, first.
func installedGo(dir string) string {
	for _, path := range filepath.SplitList(os.Getenv("PATH")) {
		program := filepath.Join(path, "go")
		list := exec.Command(program, "env", "GOROOT", "GOMODCACHE")
		list.Dir = dir
		output, err := list.Output()
		if paths := strings.Fields(string(output)); err == nil && len(paths) == 2 && !strings.HasPrefix(paths[0], paths[1]) {
			return program
		}
	}
	Skip("no go on the PATH outside the module cache")
	return ""
}

var _ = Describe("running a go run under trace", func() {
	var dir, program string
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/traced\n\ngo 1.24\n"), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "main.go"), []byte(goProgram), 0o600)).To(Succeed())
		GinkgoT().Setenv("GOROOT", "")
		GinkgoT().Setenv("GOTOOLCHAIN", "local")
		GinkgoT().Setenv("GOWORK", "off")
		GinkgoT().Setenv("GOFLAGS", "")
		program = installedGo(dir)
	})
	run := func(options telltale.StartOptions) (*telltale.Result, string) {
		output := &bytes.Buffer{}
		options.DataDir, options.Dir, options.Stdout, options.Stderr = GinkgoT().TempDir(), dir, output, output
		options.Command = []string{program, "run", "."}
		started, err := telltale.Start(context.Background(), options)
		Expect(err).NotTo(HaveOccurred())
		result, err := started.Wait()
		Expect(err).NotTo(HaveOccurred(), output.String())
		Expect(result.ExitCode).To(Equal(0), output.String())
		Expect(output.String()).To(ContainSubstring("ran"))
		return result, output.String()
	}

	It("records the commands the program runs, with those that fail to start", func() {
		result, _ := run(telltale.StartOptions{})
		Expect(result.Command).To(Equal([]string{program, "run", "."}))
		Expect(result.Captures).To(HaveLen(1))
		Expect(result.Captures[0].Kind).To(Equal("exec"))
		Expect(result.Captures[0].Target).To(Equal(target.Target{Seam: target.Proxy}))
		Expect(result.Captures[0].Summary).To(And(HaveKeyWithValue("executions", BeNumerically("==", 3)), HaveKeyWithValue("failures", BeNumerically("==", 2))))
	})

	It("serves the exec capture the run asked for, by its name filter", func() {
		result, _ := run(telltale.StartOptions{Traces: []telltale.TraceSpec{{Kind: "exec", Params: json.RawMessage(`{"name":"sh"}`)}}})
		Expect(result.Captures).To(HaveLen(1))
		Expect(result.Captures[0].Summary).To(HaveKeyWithValue("executions", BeNumerically("==", 1)))
	})

	It("leaves the build alone when opted out", func() {
		result, _ := run(telltale.StartOptions{NoGoOverlay: true})
		Expect(result.Captures).To(BeEmpty())
	})

	It("refuses an exec capture on the proxy seam for a command it cannot overlay", func() {
		_, err := telltale.Start(context.Background(), telltale.StartOptions{DataDir: GinkgoT().TempDir(), Command: []string{"true"},
			Traces: []telltale.TraceSpec{{Kind: "exec", Params: json.RawMessage(`{"target":{"seam":"proxy"}}`)}}})
		Expect(err).To(MatchError(ContainSubstring("go run or go test")))
	})
})
