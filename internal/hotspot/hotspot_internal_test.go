package hotspot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/flanksource/telltale/pkg/agentclient"
	"github.com/flanksource/telltale/pkg/tracing/stacks"
	"github.com/flanksource/telltale/pkg/tracing/tracingtest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fake is a source that answers reading and err, noting on tried that it ran.
func fake(name string, tried *[]string, reading Reading, err error) Source {
	return Source{Name: name, Seconds: requested, Read: func(context.Context, int, int) (Reading, error) {
		*tried = append(*tried, name)
		return reading, err
	}}
}

func stackOf(value int64, functions ...string) Stack {
	stack := Stack{Value: value}
	for _, name := range functions {
		stack.Frames = append(stack.Frames, Frame{Frame: stacks.Frame{Func: name}})
	}
	return stack
}

func options(pid int, sources ...Source) Options {
	return Options{Target: Target{PID: pid, Seconds: 1, Limit: 10}, Stacks: 1, Sources: func(string) []Source { return sources }}
}

func sleeper() *exec.Cmd {
	GinkgoHelper()
	cmd := exec.Command("sleep", "60")
	Expect(cmd.Start()).To(Succeed())
	DeferCleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

var _ = Describe("Profile", func() {
	It("uses the first source that reads, and says why those before it could not", func() {
		var tried []string
		report, err := Profile(context.Background(), options(sleeper().Process.Pid,
			fake("agent", &tried, Reading{}, errors.New("no agent")),
			fake("gops", &tried, Reading{Basis: BasisCPU, Unit: "nanoseconds", Stacks: []Stack{stackOf(5, "main.work")}}, nil),
			fake("native", &tried, Reading{}, nil)))
		Expect(err).NotTo(HaveOccurred())
		Expect(tried).To(Equal([]string{"agent", "gops"}))
		Expect(report.Source).To(Equal("gops"))
		Expect(report.Basis).To(Equal(BasisCPU))
		Expect(report.Unavailable).To(Equal([]Refusal{{Source: "agent", Reason: "no agent"}}))
		Expect(report.CPUPercent).NotTo(BeNil())
		Expect(report.Pretty().String()).To(And(ContainSubstring("gops CPU profile"), ContainSubstring("no agent"), ContainSubstring("main.work"), Not(ContainSubstring("not CPU time"))))
	})

	It("is an error with every reason when no source reads", func() {
		var tried []string
		_, err := Profile(context.Background(), options(sleeper().Process.Pid,
			fake("gops", &tried, Reading{}, stacks.ErrNoGopsAgent), fake("native", &tried, Reading{}, fmt.Errorf("sample: %w", os.ErrPermission))))
		Expect(err).To(And(MatchError(stacks.ErrNoGopsAgent), MatchError(os.ErrPermission)))
	})

	It("refuses a process that exited before trying a source", func() {
		cmd := sleeper()
		Expect(cmd.Process.Kill()).To(Succeed())
		_ = cmd.Wait()
		var tried []string
		_, err := Profile(context.Background(), options(cmd.Process.Pid, fake("native", &tried, Reading{}, nil)))
		Expect(err).To(MatchError(ContainSubstring("is not running")))
		Expect(tried).To(BeEmpty())
	})

	It("reports the CPU of a process that exited while profiled as unknown, not 0", func() {
		cmd := sleeper()
		source := Source{Name: "native", Seconds: requested, Read: func(context.Context, int, int) (Reading, error) {
			Expect(cmd.Process.Kill()).To(Succeed())
			_ = cmd.Wait()
			return Reading{Basis: BasisWall, Unit: "samples"}, nil
		}}
		report, err := Profile(context.Background(), options(cmd.Process.Pid, source))
		Expect(err).NotTo(HaveOccurred())
		Expect(report.CPUPercent).To(BeNil())
		Expect(report.CPUError).NotTo(BeEmpty())
		Expect(report.Pretty().String()).To(And(ContainSubstring("CPU use unknown"), ContainSubstring("may not have been idle")))
	})

	It("ranks functions by self, counting a recursive one once in its total", func() {
		report := &Result{}
		report.rank(Reading{Unit: "samples", Stacks: []Stack{
			stackOf(60, "leaf", "walk", "walk", "main"), stackOf(10, "leaf", "walk", "walk", "main"), stackOf(30, "walk", "main"),
		}}, Options{Target: Target{Limit: 2}, Stacks: 1})
		Expect(report.Total).To(Equal(int64(100)))
		Expect(report.Functions).To(Equal([]Hot{
			{Func: "leaf", Self: 70, SelfPercent: 70, Total: 70, TotalPercent: 70, unit: "samples"},
			{Func: "walk", Self: 30, SelfPercent: 30, Total: 100, TotalPercent: 100, unit: "samples"},
		}))
		Expect(report.Stacks).To(HaveExactElements(And(HaveField("Value", int64(70)), HaveField("Percent", 70.0))))
	})
})

var _ = Describe("Sources", func() {
	It("reads the CPU time of a process from the telltale agent it embeds", func() {
		config := GinkgoT().TempDir()
		child := tracingtest.StartGoChild(tracingtest.GoChildBinary(GinkgoT().TempDir()), "-agent-config", config)
		registry := agentclient.NewRegistry()
		registry.Dir = filepath.Join(config, "telltale", "agents")
		report, err := Profile(context.Background(), options(child.PID, Sources(SourceOptions{Registry: registry}, RuntimeGo)...))
		Expect(err).NotTo(HaveOccurred())
		Expect(report.Runtime).To(Equal(RuntimeGo))
		Expect(report.Source).To(Equal("agent"))
		Expect(report.Unavailable).To(BeEmpty())
		Expect(report.Functions).To(ContainElement(And(HaveField("Func", "main.burnCPU"), HaveField("TotalPercent", BeNumerically(">", 50)))))
	})

	// A gops agent profiles for 30s, which its client cannot shorten.
	It("fall back to the gops agent of a process whose telltale agent is out of reach", func() {
		gopsDir := GinkgoT().TempDir()
		GinkgoT().Setenv("GOPS_CONFIG_DIR", gopsDir)
		child := tracingtest.StartGoChild(tracingtest.GoChildBinary(GinkgoT().TempDir()), "-gops", gopsDir, "-agent-config", GinkgoT().TempDir())
		registry := agentclient.NewRegistry()
		registry.Dir = GinkgoT().TempDir()
		report, err := Profile(context.Background(), options(child.PID, Sources(SourceOptions{Registry: registry}, RuntimeGo)...))
		Expect(err).NotTo(HaveOccurred())
		Expect(report.Source).To(Equal("gops"))
		Expect(report.Seconds).To(Equal(30))
		Expect(report.Unavailable).To(HaveExactElements(HaveField("Source", "agent")))
		Expect(report.Functions).To(ContainElement(And(HaveField("Func", "main.burnCPU"), HaveField("TotalPercent", BeNumerically(">", 50)))))
		GinkgoWriter.Println(report.Pretty().String())
	})

	It("say why a process has no agent", func() {
		registry := agentclient.NewRegistry()
		registry.Dir = GinkgoT().TempDir()
		GinkgoT().Setenv("GOPS_CONFIG_DIR", GinkgoT().TempDir())
		_, err := agentSource(registry).Read(context.Background(), os.Getpid(), 1)
		Expect(err).To(MatchError(ContainSubstring("embeds no telltale agent")))
		_, err = gopsSource().Read(context.Background(), os.Getpid(), 1)
		Expect(err).To(MatchError(stacks.ErrNoGopsAgent))
	})

	It("have no native one on an OS without a sampler", func() {
		_, err := nativeSource("windows").Read(context.Background(), os.Getpid(), 1)
		Expect(err).To(MatchError(errors.ErrUnsupported))
	})

	It("rank a captured native sample by its busy calls, unnamed ones by offset", func() {
		text, err := os.ReadFile("../../pkg/tracing/stacks/testdata/sample-supervisor.txt")
		Expect(err).NotTo(HaveOccurred())
		sample, err := stacks.ParseNativeSample(string(text))
		Expect(err).NotTo(HaveOccurred())
		report := &Result{}
		report.rank(nativeReading(sample, nil), Options{Target: Target{Limit: 200}, Stacks: 1})
		Expect(report.Basis).To(Equal(BasisWall))
		Expect(report.Functions[0]).To(And(HaveField("Func", "__sysctl"), HaveField("Self", int64(100))))
		Expect(report.Functions).To(ContainElements(HaveField("Func", "gavel+0x92638"), And(HaveField("Func", "read"), HaveField("MayWait", true))))
		Expect(report.Functions).NotTo(ContainElement(HaveField("Func", "__psynch_cvwait")))
		Expect(report.Waiting[0].Func).To(Equal("__psynch_cvwait"))
	})
})
