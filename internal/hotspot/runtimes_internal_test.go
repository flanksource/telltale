package hotspot

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/agentclient"
	"github.com/flanksource/telltale/pkg/tracing/stacks"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const busyNode = `
function burnHere(end) { let s = 0; while (Date.now() < end) for (let i = 0; i < 1e4; i++) s += i * i; return s }
function tick() { burnHere(Date.now() + 50); setTimeout(tick, 10) }
console.log("ready")
if (process.argv[1] === "forever") for (;;) burnHere(Date.now() + 50)
tick()
`

// startReady runs a program and waits for it to print its first byte.
func startReady(name string, args ...string) int {
	GinkgoHelper()
	cmd := exec.Command(name, args...)
	stdout, err := cmd.StdoutPipe()
	Expect(err).NotTo(HaveOccurred())
	Expect(cmd.Start()).To(Succeed())
	DeferCleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	_, err = stdout.Read(make([]byte, 1))
	Expect(err).NotTo(HaveOccurred())
	return cmd.Process.Pid
}

// everywhere finds every process in reach.
func everywhere(int, ...string) error { return nil }

func names(sources []Source) []string {
	found := make([]string, len(sources))
	for i, source := range sources {
		found[i] = source.Name
	}
	return found
}

func cancelledAfter(d time.Duration) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	DeferCleanup(cancel)
	return ctx
}

var _ = Describe("language runtimes", func() {
	It("each have their own source between the agent and the native sampler", func() {
		native := nativeSource(runtime.GOOS).Name
		for language, source := range map[string]string{
			RuntimeGo: "gops", "": "gops", RuntimeJava: "jfr", RuntimeNode: "inspector", RuntimePython: "py-spy", RuntimeRuby: "rbspy", RuntimeDotnet: "dotnet-trace",
		} {
			Expect(names(Sources(SourceOptions{Registry: agentclient.NewRegistry()}, language))).To(Equal([]string{"agent", source, native}), language)
		}
	})

	It("are told by the program a process runs", func() {
		found := map[string]string{}
		for _, name := range []string{"java", "node", "python3.14", "Python", "python3.14t", "ruby", "ruby3.3", "dotnet", "pythonista", "nodemon", "javac"} {
			for _, program := range runtimePrograms {
				if program.name.MatchString(name) {
					found[name] = program.runtime
				}
			}
		}
		Expect(found).To(Equal(map[string]string{
			"java": RuntimeJava, "node": RuntimeNode, "python3.14": RuntimePython, "Python": RuntimePython, "python3.14t": RuntimePython,
			"ruby": RuntimeRuby, "ruby3.3": RuntimeRuby, "dotnet": RuntimeDotnet,
		}))
		Expect(detectRuntime(context.Background(), os.Getpid())).To(Equal(RuntimeGo))
		Expect(detectRuntime(context.Background(), sleeper().Process.Pid)).To(BeEmpty())
	})

	DescribeTable("are not changed without --attach, and say what it would do", func(source Source, sideEffect string) {
		_, err := source.Read(context.Background(), sleeper().Process.Pid, 1)
		Expect(errors.Is(err, errNeedsAttach)).To(BeTrue())
		Expect(err).To(MatchError(ContainSubstring(sideEffect)))
	},
		Entry("Java", jfrSource(false, everywhere), "starts a Flight Recorder recording"),
		Entry("Node.js", inspectorSource(false, everywhere), "SIGUSR1"),
	)
})

var _ = Describe("a Node.js process", func() {
	ports := func(pid int) func() ([]int, error) {
		return func() ([]int, error) { return clickyprocess.ListeningPorts(context.Background(), pid) }
	}

	DescribeTable("is profiled by function, its debugger closed after", func(mode, function string) {
		pid := startReady("node", "-e", busyNode, mode)
		report, err := Profile(context.Background(), options(pid, inspectorSource(true, everywhere)))
		Expect(err).NotTo(HaveOccurred())
		Expect(report.Runtime).To(Equal(RuntimeNode))
		Expect(report.Functions).To(ContainElement(And(HaveField("Func", function), HaveField("TotalPercent", BeNumerically(">", 50)))))
		Expect(ports(pid)()).To(BeEmpty())
	},
		// V8 inlines burnHere, so its caller is what a profile is sure to have.
		Entry("when it returns to its event loop", "loop", "tick"),
		Entry("when it never does", "forever", "(anonymous)"),
	)

	It("has its debugger closed when the profile is cut short", func() {
		pid := startReady("node", "-e", busyNode, "loop")
		_, err := inspectorSource(true, everywhere).Read(cancelledAfter(time.Second), pid, 60)
		Expect(err).To(MatchError(context.DeadlineExceeded))
		Expect(ports(pid)()).To(BeEmpty())
	})

	It("is not sent a signal that would end it", func() {
		pid := startReady("node", "--disable-sigusr1", "-e", busyNode, "loop")
		_, err := inspectorSource(true, everywhere).Read(context.Background(), pid, 1)
		Expect(err).To(MatchError(ContainSubstring("does not handle SIGUSR1")))
		Consistently(func() error { return syscall.Kill(pid, 0) }, 300*time.Millisecond).Should(Succeed())
	})
})

var _ = Describe("a JVM", func() {
	recordings := func(pid int) string {
		output, err := exec.Command("jcmd", strconv.Itoa(pid), "JFR.check").CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
		return string(output)
	}
	workload := func() int {
		dir := GinkgoT().TempDir()
		output, err := exec.Command("javac", "-d", dir, "../../pkg/tracing/jfr/testdata/gen/Workload.java").CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
		cmd := exec.Command("java", "-cp", dir, "jfrfixture.Workload", "120000")
		Expect(cmd.Start()).To(Succeed())
		DeferCleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		Eventually(func() error { return exec.Command("jcmd", strconv.Itoa(cmd.Process.Pid), "VM.version").Run() }, 20*time.Second).Should(Succeed())
		return cmd.Process.Pid
	}

	It("is profiled by method, its recording stopped after, also when it is cut short", func() {
		pid := workload()
		one := options(pid, jfrSource(true, everywhere))
		one.Seconds = 2
		report, err := Profile(context.Background(), one)
		Expect(err).NotTo(HaveOccurred())
		Expect(report.Runtime).To(Equal(RuntimeJava))
		Expect(report.Functions).To(ContainElement(HaveField("Func", "jfrfixture.Workload.burn")))
		Expect(recordings(pid)).To(ContainSubstring("No available recordings"))

		_, err = jfrSource(true, everywhere).Read(cancelledAfter(3*time.Second), pid, 60)
		Expect(err).To(MatchError(context.DeadlineExceeded))
		Expect(recordings(pid)).To(ContainSubstring("No available recordings"))
	})
})

var _ = Describe("a process read by an external profiler", func() {
	// scripted is t run as a shell script, whose $out is the file it writes.
	scripted := func(t tool, body string) Source {
		path := filepath.Join(GinkgoT().TempDir(), t.name)
		Expect(os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700)).To(Succeed())
		t.lookFor = func(string) (string, error) { return path, nil }
		t.args = func(_, _ int, out string) []string { return []string{out} }
		return toolSource(t)
	}

	It("has the frames py-spy and rbspy write", func() {
		reading, err := scripted(pySpy, `printf '%s\n' '<module> (busy.py:12);hash burn (lib/util (old).py:7) 40' '<module> (busy.py:12);_PyEval 2' > "$1"`).Read(context.Background(), 1, 1)
		Expect(err).NotTo(HaveOccurred())
		Expect(reading.Basis).To(Equal(BasisWall))
		Expect(reading.Stacks).To(Equal([]Stack{
			{Value: 40, Frames: []Frame{{Frame: stacks.Frame{Func: "hash burn", File: "lib/util (old).py", Line: 7}}, {Frame: stacks.Frame{Func: "<module>", File: "busy.py", Line: 12}}}},
			{Value: 2, Frames: []Frame{{Frame: stacks.Frame{Func: "_PyEval"}}, {Frame: stacks.Frame{Func: "<module>", File: "busy.py", Line: 12}}}},
		}))
		Expect(parseRbSpyFrame("block in <main> - /srv/busy.rb:7")).To(Equal(stacks.Frame{Func: "block in <main>", File: "/srv/busy.rb", Line: 7}))
		Expect(parseRbSpyFrame("sqrt [c function] - (unknown)")).To(Equal(stacks.Frame{Func: "sqrt [c function]", File: "(unknown)"}))
	})

	It("says what the profiler said when it fails, or what it would give when it is absent", func() {
		_, err := scripted(pySpy, "echo 'This program requires root on OSX.' >&2\nexit 1").Read(context.Background(), 1, 1)
		Expect(err).To(MatchError(ContainSubstring("requires root")))
		absent := pySpy
		absent.lookFor = func(string) (string, error) { return "", exec.ErrNotFound }
		_, err = toolSource(absent).Read(context.Background(), 1, 1)
		Expect(err).To(And(MatchError(exec.ErrNotFound), MatchError(ContainSubstring("the Python functions"))))
	})

	It("is let go of by a profiler that is interrupted, not killed", func() {
		letGo := filepath.Join(GinkgoT().TempDir(), "let-go")
		_, err := scripted(pySpy, "trap 'touch "+letGo+"; exit 0' INT\nwhile :; do sleep 0.1; done").Read(cancelledAfter(500*time.Millisecond), 1, 60)
		Expect(err).To(HaveOccurred())
		Expect(letGo).To(BeAnExistingFile())
	})

	It("refuses a stack without a count", func() {
		_, err := parseCollapsed("main;work", parsePySpyFrame)
		Expect(err).To(MatchError(ContainSubstring("no count")))
	})
})
