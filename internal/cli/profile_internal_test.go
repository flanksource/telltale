package cli

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os/exec"
	"strconv"

	"github.com/flanksource/clicky/rpc"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("telltale profile over HTTP", func() {
	// profiled runs the command as the HTTP API does, and is what it said of
	// each source it tried.
	profiled := func(args ...string) (string, error) {
		root := NewRoot("test")
		notices := &bytes.Buffer{}
		root.SetOut(&bytes.Buffer{})
		root.SetErr(notices)
		root.SetArgs(append([]string{"profile", "--seconds", "1"}, args...))
		err := root.ExecuteContext(rpc.ContextWithRequest(context.Background(), httptest.NewRequest("POST", "/api/v1/profile", nil)))
		return notices.String(), err
	}

	It("refuses --attach before it tries a source, and tries them without it", func() {
		target := exec.Command("sleep", "60")
		Expect(target.Start()).To(Succeed())
		DeferCleanup(func() { _ = target.Process.Kill(); _ = target.Wait() })
		pid := strconv.Itoa(target.Process.Pid)
		for _, args := range [][]string{{"--attach", pid}, {"--attach", "--syscalls", pid}} {
			notices, err := profiled(args...)
			Expect(err).To(MatchError(ContainSubstring("only supported by the local CLI")))
			Expect(notices).NotTo(ContainSubstring("Trying"))
		}
		notices, _ := profiled(pid)
		Expect(notices).To(ContainSubstring("Trying agent"))
	})
})
