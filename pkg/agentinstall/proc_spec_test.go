package agentinstall

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type processTransport struct {
	output string
	err    error
}

func (t processTransport) Run(_ context.Context, args []string, _ io.Reader) ([]byte, error) {
	Expect(args).To(Equal([]string{"sh", "-c", javaProcessesScript, "telltale-java-processes", "/proc"}))
	return []byte(t.output), t.err
}

type procFixtureTransport struct {
	Transport
	root string
}

func (t procFixtureTransport) Run(ctx context.Context, args []string, input io.Reader) ([]byte, error) {
	Expect(args).To(Equal([]string{"sh", "-c", javaProcessesScript, "telltale-java-processes", "/proc"}))
	args = slices.Clone(args)
	args[4] = t.root
	return t.Transport.Run(ctx, args, input)
}

func writeProcFixture(root string, executables map[string]string) {
	Expect(os.MkdirAll(filepath.Join(root, "self"), 0o700)).To(Succeed())
	for pid, executable := range executables {
		Expect(os.Mkdir(filepath.Join(root, pid), 0o700)).To(Succeed())
		Expect(os.Symlink(executable, filepath.Join(root, pid, "exe"))).To(Succeed())
	}
}

var _ = Describe("container Java process discovery", func() {
	DescribeTable("requires exactly one readable JVM",
		func(output string, want int, message string) {
			pid, err := javaPID(context.Background(), processTransport{output: output})
			if message != "" {
				Expect(err).To(MatchError(ContainSubstring(message)))
			} else {
				Expect(err).NotTo(HaveOccurred())
				Expect(pid).To(Equal(want))
			}
		},
		Entry("a JVM behind an init process", "321\n", 321, ""),
		Entry("no JVM", "", 0, "no Java process"),
		Entry("several JVMs", "321\n456\n", 0, "--pid"),
		Entry("invalid PID", "invalid\n", 0, "invalid"),
		Entry("zero PID", "0\n", 0, "invalid"),
	)

	It("reports a failed proc inspection", func() {
		_, err := javaPID(context.Background(), processTransport{err: errors.New("permission denied")})
		Expect(err).To(MatchError(ContainSubstring("permission denied")))
	})

	It("scans proc executables with no ps, jps, java or PATH Java home", func() {
		directory := GinkgoT().TempDir()
		root := filepath.Join(directory, "proc")
		tools := filepath.Join(directory, "tools")
		Expect(os.Mkdir(tools, 0o700)).To(Succeed())
		for _, name := range []string{"sh", "readlink"} {
			path, err := exec.LookPath(name)
			Expect(err).NotTo(HaveOccurred())
			Expect(os.Symlink(path, filepath.Join(tools, name))).To(Succeed())
		}
		writeProcFixture(root, map[string]string{"1": "/sbin/init", "321": "/opt/Java Home/jre/bin/java", "456": "/usr/bin/sh"})
		GinkgoT().Setenv("PATH", tools)
		pid, err := javaPID(context.Background(), procFixtureTransport{Transport: CommandTransport{Destination: Destination{Kind: "local"}}, root: root})
		Expect(err).NotTo(HaveOccurred())
		Expect(pid).To(Equal(321))
	})
})
