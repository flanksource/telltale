package hotspot

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("perf on linux", func() {
	It("measures the CPU time of a busy process, or says what keeps it from doing so", func() {
		busy := exec.Command("sh", "-c", "while :; do :; done")
		Expect(busy.Start()).To(Succeed())
		DeferCleanup(func() { _ = busy.Process.Kill(); _ = busy.Wait() })
		host, err := readPerfHost()
		Expect(err).NotTo(HaveOccurred())
		if err := host.refusal(); err != nil {
			_, read := perfSource().Read(context.Background(), busy.Process.Pid, 1)
			Expect(read).To(MatchError(err.Error()))
			Skip("perf may not sample here: " + err.Error())
		}
		if err := exec.Command("perf", "version").Run(); err != nil {
			Skip("perf does not run here: " + err.Error())
		}
		report, err := Profile(context.Background(), options(busy.Process.Pid, perfSource()))
		Expect(err).NotTo(HaveOccurred())
		Expect(report.Basis).To(Equal(BasisCPU))
		Expect(report.Total).To(BeNumerically(">", perfRate/4))
		GinkgoWriter.Println(report.Pretty().String())
	})

	It("tells a signal a process handles from one that would end it", func() {
		handled := startReady("sh", "-c", "trap : USR1; echo ready; while :; do sleep 1; done")
		Expect(catches(handled, sigUSR1)).To(BeTrue())
		Expect(catches(sleeper().Process.Pid, sigUSR1)).To(BeFalse())
	})

	It("does not signal a process in another network namespace", func() {
		if err := exec.Command("unshare", "--user", "--net", "true").Run(); err != nil {
			Skip("unshare may make no namespaces here: " + err.Error())
		}
		mark := filepath.Join(GinkgoT().TempDir(), "signalled")
		apart := startReady("unshare", "--user", "--net", "sh", "-c", "trap 'touch "+mark+"' USR1; echo ready; while :; do sleep 0.1; done")
		_, err := inspectorSource(true, sharesNamespaces).Read(context.Background(), apart, 1)
		Expect(err).To(MatchError(ContainSubstring("net namespace")))
		Consistently(mark, 500*time.Millisecond).ShouldNot(BeAnExistingFile())
		Expect(sharesNamespaces(sleeper().Process.Pid, "net", "pid", "mnt")).To(Succeed())
	})

	DescribeTable("counts system calls and leaves the process running", func(tool string, source SyscallSource) {
		if _, err := exec.LookPath(tool); err != nil {
			Skip(tool + " is not here: " + err.Error())
		}
		busy := startReady("sh", "-c", "echo ready; while :; do cat /dev/null; done")
		reading, err := source.Read(context.Background(), busy, 1)
		if err != nil && regexp.MustCompile(`not permitted|[Pp]ermission|CAP_|not found for kernel`).MatchString(err.Error()) {
			Skip(tool + " may not trace here: " + err.Error())
		}
		Expect(err).NotTo(HaveOccurred())
		Expect(reading.Calls).NotTo(BeEmpty())
		status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", busy))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(status)).To(And(MatchRegexp(`TracerPid:\s+0\n`), Not(MatchRegexp(`State:\s+[Tt]`))))
	},
		Entry("from perf trace", "perf", perfTraceSource()),
		Entry("from strace", "strace", straceSource(true)),
	)
})
