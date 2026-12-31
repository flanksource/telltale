package process

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a listing of the host", func() {
	It("fails when it takes too long, for all that wait, and is not started again while it hangs", func() {
		var calls atomic.Int32
		released := make(chan struct{})
		sampler := NewSampler()
		sampler.timeout = 200 * time.Millisecond
		sampler.discover = func(context.Context, clickyprocess.SnapshotOptions) (*clickyprocess.Snapshot, error) {
			if calls.Add(1) == 1 {
				<-released // even its context does not end it
			}
			return clickyprocess.NewSnapshot([]clickyprocess.Process{{PID: 7, Command: "sleep"}}), nil
		}
		failures := make(chan error, 3)
		started := time.Now()
		for range 3 {
			go func() { _, err := sampler.Observe(context.Background(), Selection{}); failures <- err }()
		}
		for range 3 {
			Eventually(failures, 5*time.Second).Should(Receive(MatchError(ErrList)))
		}
		Expect(time.Since(started)).To(BeNumerically("<", 2*time.Second))
		_, err := sampler.Observe(context.Background(), Selection{})
		Expect(err).To(MatchError(ContainSubstring("ps took longer than 200ms")))
		Expect(calls.Load()).To(BeEquivalentTo(1))
		close(released)
		Eventually(func() error { _, err := sampler.Observe(context.Background(), Selection{}); return err }, 5*time.Second).Should(Succeed())
	})
	It("lets go of one whose capture ends, and goes on for the others", func() {
		released := make(chan struct{})
		sampler := NewSampler()
		sampler.discover = func(ctx context.Context, _ clickyprocess.SnapshotOptions) (*clickyprocess.Snapshot, error) {
			<-released
			return clickyprocess.NewSnapshot(nil), ctx.Err()
		}
		ctx, cancel := context.WithCancel(context.Background())
		first, second := make(chan error, 1), make(chan error, 1)
		go func() { _, err := sampler.Observe(ctx, Selection{}); first <- err }()
		Eventually(func() bool { sampler.mu.Lock(); defer sampler.mu.Unlock(); return sampler.running != nil }).Should(BeTrue())
		go func() { _, err := sampler.Observe(context.Background(), Selection{}); second <- err }()
		cancel()
		Eventually(first).Should(Receive(MatchError(context.Canceled)))
		close(released)
		Eventually(second).Should(Receive(BeNil()))
	})
	It("keeps no more of a command than its limit, and says a failure is one of the listing", func() {
		sampler := NewSampler()
		sampler.discover = func(context.Context, clickyprocess.SnapshotOptions) (*clickyprocess.Snapshot, error) {
			return clickyprocess.NewSnapshot([]clickyprocess.Process{{PID: 7, Command: "ld " + strings.Repeat("o", 1<<20)}, {PID: 8, PPID: 7, Command: "sleep"}}), nil
		}
		seen, err := sampler.Observe(context.Background(), Selection{Root: 7})
		Expect(err).NotTo(HaveOccurred())
		Expect(seen.Processes).To(HaveLen(2))
		Expect(seen.Processes[0].Command).To(And(HaveLen(MaxCommandBytes), HavePrefix("ld ooo")))
		Expect(seen.Processes[1].Command).To(Equal("sleep"))
		sampler = NewSampler()
		sampler.discover = func(context.Context, clickyprocess.SnapshotOptions) (*clickyprocess.Snapshot, error) {
			return nil, errors.New("no ps")
		}
		_, err = sampler.Observe(context.Background(), Selection{})
		Expect(err).To(MatchError(ErrList))
	})
})
