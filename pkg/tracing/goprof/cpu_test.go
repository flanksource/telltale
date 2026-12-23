package goprof_test

import (
	"context"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/flanksource/telltale/pkg/tracing/goprof"
	"github.com/google/gops/signal"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// gopsAnswering is a gops agent that answers a CPU profile request with reply.
func gopsAnswering(reply []byte) goprof.Addresses {
	GinkgoHelper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(listener.Close)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		request := make([]byte, 1)
		if _, err := io.ReadFull(conn, request); err == nil && request[0] == signal.CPUProfile {
			_, _ = conn.Write(reply)
		}
	}()
	return goprof.Addresses{Gops: func(int) (string, bool) { return listener.Addr().String(), true }}
}

var _ = Describe("CPUTime", func() {
	It("is the CPU time by stack of a gops agent's profile", func() {
		path := filepath.Join(GinkgoT().TempDir(), "cpu.pprof")
		Expect(exec.Command(goChild, "-cpuprofile", path).Run()).To(Succeed())
		profile, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		samples, err := goprof.CPUTime(context.Background(), gopsAnswering(profile), os.Getpid(), goprof.CheckpointOptions{Source: goprof.SourceGops})
		Expect(err).NotTo(HaveOccurred())
		Expect(samples).To(HaveEach(And(HaveField("SampleType", "cpu"), HaveField("Unit", "nanoseconds"))))
		Expect(samples).To(ContainElement(HaveField("Frames", ContainElement(HaveField("Func", "main.burnCPU")))))
	})

	It("is an error when the agent answers no profile, as one already profiling does", func() {
		_, err := goprof.CPUTime(context.Background(), gopsAnswering(nil), os.Getpid(), goprof.CheckpointOptions{Source: goprof.SourceGops})
		Expect(err).To(MatchError(ContainSubstring("parse gops cpu profile")))
	})
})
