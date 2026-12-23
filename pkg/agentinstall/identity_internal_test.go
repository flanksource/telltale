//go:build !linux && !windows

package agentinstall

import (
	"context"
	"os/exec"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the identity of a local process", func() {
	It("holds while the process lives and is an error once it is gone, with no ps on PATH", func(ctx context.Context) {
		child := exec.Command("sleep", "30")
		Expect(child.Start()).To(Succeed())
		DeferCleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
		GinkgoT().Setenv("PATH", GinkgoT().TempDir())
		transport := CommandTransport{Destination: Destination{Kind: "local"}}

		first, err := processIdentity(ctx, transport, false, child.Process.Pid)
		Expect(err).NotTo(HaveOccurred())
		Expect(first).NotTo(BeEmpty())
		Expect(processIdentity(ctx, transport, false, child.Process.Pid)).To(Equal(first))

		Expect(child.Process.Kill()).To(Succeed())
		_ = child.Wait()
		_, err = processIdentity(ctx, transport, false, child.Process.Pid)
		Expect(err).To(HaveOccurred())
	})
})
