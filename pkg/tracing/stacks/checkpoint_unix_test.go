//go:build unix

package stacks_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/flanksource/telltale/pkg/tracing/stacks"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("stack process resolution", func() {
	It("reports cancellation when the running process listing is killed", func() {
		dir := GinkgoT().TempDir()
		started := filepath.Join(dir, "started")
		script, err := os.ReadFile("testdata/blocked-ps.sh")
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "ps"), script, 0o700)).To(Succeed())
		GinkgoT().Setenv("PATH", dir)
		GinkgoT().Setenv("TELLTALE_TEST_PS_STARTED", started)
		ctx, cancel := context.WithCancel(context.Background())
		DeferCleanup(cancel)
		resolved := make(chan error, 1)
		go func() {
			_, err := stacks.Resolve(ctx, os.Getpid(), "", 0)
			resolved <- err
		}()
		Eventually(started).Should(BeAnExistingFile())
		cancel()
		Eventually(resolved).Should(Receive(&err))
		Expect(err).To(MatchError(context.Canceled))
		var killed *exec.ExitError
		Expect(errors.As(err, &killed)).To(BeTrue())
	})
})
