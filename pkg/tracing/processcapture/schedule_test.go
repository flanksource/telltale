package processcapture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/groups"
	"github.com/flanksource/telltale/pkg/tracing/process"
	"github.com/flanksource/telltale/pkg/tracing/target"
	"github.com/flanksource/telltale/pkg/tracing/tracingtest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a capture that reads open files less often than metrics", func() {
	It("reads them when a process is first seen, at the interval and at the end, and keeps their count between", func() {
		backend := openRecords(GinkgoT().TempDir())
		store, err := NewStore(StoreOptions{Backend: backend, Stream: "capture", NoFacetIndex: true})
		Expect(err).NotTo(HaveOccurred())
		run := &capture{store: store, params: Params{Options: Options{Facets: []string{Files}}}, facets: facetSchedule{every: 5 * time.Second, interval: time.Second}}
		started, at := time.Unix(900, 0), time.Unix(1000, 0).UTC()
		read := map[int][]int{}
		tick := func(second int, final bool, pids ...int) {
			GinkgoHelper()
			now := at.Add(time.Duration(second)*time.Second - time.Duration(second%2)*20*time.Millisecond)
			run.facets.begin(now, final)
			snapshot := groups.Snapshot{Frame: groups.Frame{SampledAt: now}, Descriptors: map[int][]clickyprocess.Descriptor{}, Alive: func(string) bool { return true }}
			for _, pid := range pids {
				p := clickyprocess.Process{PID: pid, Command: "worker", StartedAt: &started}
				if pid == 3 {
					p.Command = " "
				}
				snapshot.Observed = append(snapshot.Observed, process.Observed{Process: p})
				if run.facets.due(process.Key(p)) {
					read[pid] = append(read[pid], second)
					snapshot.Descriptors[pid] = []clickyprocess.Descriptor{{FD: "1", Type: "REG", Name: fmt.Sprintf("/log-%d", second)}}
				}
			}
			Expect(run.record(context.Background(), snapshot, final)).To(Succeed())
		}
		for second := range 12 {
			if second < 3 {
				tick(second, false, 1)
			} else {
				tick(second, false, 1, 2, 3)
			}
		}
		tick(12, true, 1, 2)
		Expect(read[1]).To(Equal([]int{0, 5, 10, 12}))
		Expect(read[2]).To(Equal([]int{3, 8, 12}))
		metrics, _ := recorded(backend, "capture-metrics")
		Expect(metrics).To(HaveLen(13 + 10))
		Expect(metrics).To(HaveEach(HaveKeyWithValue("openFiles", BeNumerically("==", 1))))
		identities, _ := recorded(backend, "capture")
		Expect(identities).To(HaveLen(2), "a process without a command is left out")
	})
})

var _ = Describe("failed readings", func() {
	const secret = "hunter2"
	flaky := fmt.Errorf("%w: ps row %q", process.ErrList, secret)
	// start captures over answers, the last of which is repeated.
	start := func(answers ...error) (*query.Session, func() int, error) {
		calls := make(chan int, 1)
		calls <- 0
		pids := func() (map[int]bool, error) {
			call := <-calls
			calls <- call + 1
			if err := answers[min(call, len(answers)-1)]; err != nil {
				return nil, err
			}
			return map[int]bool{os.Getpid(): true}, nil
		}
		env := tracingtest.NewEnv(map[string]tracing.TracePlugin{Kind: NewKind(process.NewSampler(), KindOptions{PIDs: pids, FailedTicks: 3})})
		managed, err := env.Runtime.Start(dbcontext.New(), tracing.StartRequest{Kind: Kind, Params: []byte(`{"interval":"250ms"}`)})
		if err != nil {
			return nil, nil, err
		}
		return managed.Session(), func() int { call := <-calls; calls <- call; return call }, nil
	}
	It("heal at the next tick, and are told at the end", func() {
		session, calls, err := start(flaky, flaky, nil, flaky, flaky, nil)
		Expect(err).NotTo(HaveOccurred())
		Eventually(calls, 20*time.Second).Should(BeNumerically(">", 7))
		session.Stop("test")
		ended := tracingtest.Ended(session)
		Expect(ended.Error).To(BeEmpty())
		Expect(ended.Warning).To(Equal("process readings failed for 1 s: the host's processes could not be listed"))
	})
	It("end the capture after so many in a row, without saying what was read", func() {
		session, calls, err := start(nil, flaky)
		Expect(err).NotTo(HaveOccurred())
		ended := tracingtest.Ended(session)
		Expect(ended.Error).To(ContainSubstring("process readings failed for 1 s: the host's processes could not be listed"))
		Expect(ended.Error + ended.Warning).NotTo(ContainSubstring(secret))
		Expect(calls()).To(Equal(4))
	})
	It("end it at once when they cannot heal", func() {
		for _, lasting := range []error{target.ErrUnsupportedSeam, target.ErrInvalidTarget, os.ErrNotExist} {
			_, _, err := start(lasting)
			Expect(err).To(MatchError(lasting))
		}
		session, calls, err := start(nil, target.ErrUnsupportedSeam)
		Expect(err).NotTo(HaveOccurred())
		Expect(tracingtest.Ended(session).Error).To(ContainSubstring(target.ErrUnsupportedSeam.Error()))
		Expect(calls()).To(Equal(2))
	})
	It("end it at once when the store cannot be written", func() {
		backend := &refusingBackend{BatchAppender: openRecords(GinkgoT().TempDir()), refuse: true}
		store, err := NewStore(StoreOptions{Backend: backend, Stream: "capture"})
		Expect(err).NotTo(HaveOccurred())
		run := &capture{store: store, outage: outage{allowed: 3, interval: time.Second}}
		err = run.record(context.Background(), groups.Snapshot{Frame: groups.Frame{SampledAt: time.Unix(1, 0)}}, false)
		Expect(run.outage.tolerate(err)).To(MatchError(ContainSubstring("storage unavailable")))
		Expect(errors.Is(err, errStore)).To(BeTrue())
	})
	It("are none when the group is gone after it was seen", func() {
		session, calls, err := start(nil, os.ErrNotExist)
		Expect(err).NotTo(HaveOccurred())
		Eventually(calls, 20*time.Second).Should(BeNumerically(">", 6))
		Expect(session.Snapshot().State).To(Equal(query.SessionRunning))
		session.Stop("test")
		ended := tracingtest.Ended(session)
		Expect(ended.Error + ended.Warning).To(BeEmpty())
	})
})
