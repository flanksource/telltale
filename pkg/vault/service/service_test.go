package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestService(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault services")
}

var _ = Describe("a service that ends", func() {
	It("waits for the step that runs, which can still finish", func() {
		ctx, end := context.WithCancel(context.Background())
		begun, finished := make(chan struct{}), false
		ended := make(chan error, 1)
		go func() {
			ended <- Listener{Listen: "127.0.0.1:0"}.serve(ctx, http.NotFoundHandler(), func(ctx context.Context) {
				every(ctx, time.Hour, func() {
					step, stop := finishing(ctx, time.Minute)
					defer stop()
					close(begun)
					<-ctx.Done()
					time.Sleep(200 * time.Millisecond)
					finished = step.Err() == nil
				})
			})
		}()
		Eventually(begun).Should(BeClosed())
		end()
		Eventually(ended, "5s").Should(Receive(BeNil()))
		Expect(finished).To(BeTrue())
	})

	It("does not wait for ever", func() {
		ctx, end := context.WithCancel(context.Background())
		step, stop := finishing(ctx, 50*time.Millisecond)
		defer stop()
		end()
		Expect(step.Err()).NotTo(HaveOccurred())
		Eventually(step.Done()).Should(BeClosed())
	})
})
