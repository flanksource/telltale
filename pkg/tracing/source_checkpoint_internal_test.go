package tracing

import (
	"context"
	"sync/atomic"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("source checkpoint shutdown", func() {
	It("finishes admitted checkpoints before releasing resources and skips checkpoints during release", func() {
		src := newSource("checkpoint-shutdown", 1, defaultBufferBytes, "", false)
		handlerReturned := make(chan struct{})
		finishHandler, finishReading, finishRelease := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)
		DeferCleanup(func() {
			close(finishHandler)
			close(finishReading)
			close(finishRelease)
		})
		readingStarted, releaseStarted := make(chan struct{}), make(chan struct{})
		var reads atomic.Int32
		src.checkpoint = func(context.Context) error {
			if reads.Add(1) == 1 {
				close(readingStarted)
				<-finishReading
			}
			return nil
		}
		src.prepare(dbcontext.New(), func(dbcontext.Context) error {
			<-finishHandler
			close(handlerReturned)
			return nil
		}, func() error {
			close(releaseStarted)
			<-finishRelease
			return nil
		})
		src.start()
		first, late := make(chan error, 1), make(chan error, 1)
		go func() { first <- src.takeCheckpoint(context.Background()) }()
		Eventually(readingStarted).Should(BeClosed())
		finishHandler <- struct{}{}
		Eventually(handlerReturned).Should(BeClosed())
		Consistently(releaseStarted, 50*time.Millisecond).ShouldNot(BeClosed())
		finishReading <- struct{}{}
		Eventually(first).Should(Receive(Succeed()))
		Eventually(releaseStarted).Should(BeClosed())
		go func() { late <- src.takeCheckpoint(context.Background()) }()
		Eventually(late).Should(Receive(Succeed()))
		Expect(reads.Load()).To(Equal(int32(1)))
		finishRelease <- struct{}{}
		Eventually(src.done).Should(BeClosed())
	})
})
