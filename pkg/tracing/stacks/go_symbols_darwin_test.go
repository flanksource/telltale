package stacks_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/flanksource/telltale/pkg/tracing/stacks"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const burnSource = `package main

import "time"

var sink int

func main() { burnHere(time.Now().Add(time.Minute)) }

//go:noinline
func burnHere(end time.Time) {
	for time.Now().Before(end) {
		for i := range 100000 {
			sink += i * i
		}
	}
}
`

const cgoSource = `package main

// int zero(void) { return 0; }
import "C"

func init() { sink = int(C.zero()) }
`

// buildBurner builds burnSource, stripped of its symbols, and with cgo when
// asked, which has the host linker place the Go code.
func buildBurner(path string, cgo bool) {
	GinkgoHelper()
	dir := GinkgoT().TempDir()
	enabled := "CGO_ENABLED=0"
	if cgo {
		enabled = "CGO_ENABLED=1"
		Expect(os.WriteFile(filepath.Join(dir, "cgo.go"), []byte(cgoSource), 0o600)).To(Succeed())
	}
	Expect(os.WriteFile(filepath.Join(dir, "main.go"), []byte(burnSource), 0o600)).To(Succeed())
	Expect(os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module burner\n\ngo 1.25\n"), 0o600)).To(Succeed())
	build := exec.Command("go", "build", "-ldflags", "-s -w", "-o", path, ".")
	build.Dir, build.Env = dir, append(os.Environ(), "GOWORK=off", enabled)
	output, err := build.CombinedOutput()
	Expect(err).NotTo(HaveOccurred(), string(output))
}

func startBurner(path string, args ...string) int {
	GinkgoHelper()
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	Expect(cmd.Start()).To(Succeed())
	DeferCleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd.Process.Pid
}

func sampleProcess(pid int) stacks.NativeSample {
	GinkgoHelper()
	sampler, err := stacks.NativeSampler("darwin", stacks.NativeOptions{})
	Expect(err).NotTo(HaveOccurred())
	dump, err := sampler.Dump(context.Background(), pid)
	Expect(err).NotTo(HaveOccurred())
	sample, err := stacks.ParseNativeSample(dump.Text)
	Expect(err).NotTo(HaveOccurred())
	return sample
}

// ownNames are the names of the frames of the process's own program.
func ownNames(sample stacks.NativeSample) []string {
	var names []string
	for _, thread := range sample.Threads {
		for _, stack := range thread.Stacks {
			for _, frame := range stack.Frames {
				if sample.Main.Holds(frame.Address) {
					names = append(names, frame.Func)
				}
			}
		}
	}
	return names
}

var _ = Describe("Go frames of a stripped binary", func() {
	DescribeTable("are named from the binary the process runs", func(cgo bool) {
		path := filepath.Join(GinkgoT().TempDir(), "burner")
		buildBurner(path, cgo)
		sample := sampleProcess(startBurner(path))
		Expect(sample.Unnamed()).To(BeTrue())
		Expect(sample.NameGoFrames(path)).To(Succeed())
		Expect(sample.Unnamed()).To(BeFalse())
		running, _ := sample.Running()
		Expect(byLeaf(running)).To(HaveKeyWithValue("main.burnHere", BeNumerically(">", 100)))
	}, Entry("Go linked", false), Entry("linked by the host's linker", true))

	It("are left unnamed when the binary on disk is another build", func() {
		path := filepath.Join(GinkgoT().TempDir(), "burner")
		buildBurner(path, false)
		sample := sampleProcess(startBurner(path))
		other := path + "-next"
		buildBurner(other, true)
		Expect(os.Rename(other, path)).To(Succeed())

		err := sample.NameGoFrames(path)
		Expect(errors.Is(err, stacks.ErrBinaryChanged)).To(BeTrue(), "%v", err)
		Expect(err).To(MatchError(ContainSubstring(sample.Main.UUID)))
		Expect(ownNames(sample)).To(And(Not(BeEmpty()), HaveEach("")))
	})

	It("are an error when Go did not build the binary, or it is gone", func() {
		sample := sampleProcess(startBurner("/bin/sleep", "60"))
		err := sample.NameGoFrames("/bin/sleep")
		Expect(errors.Is(err, stacks.ErrNoGoSymbols)).To(BeTrue(), "%v", err)
		Expect(sample.NameGoFrames("/no/such/binary")).To(MatchError(os.ErrNotExist))
	})
})
