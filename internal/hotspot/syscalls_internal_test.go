package hotspot

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// These summaries are no recordings: they are written by hand to the formats
// perf's builtin-trace.c and strace's count.c print.
const (
	syntheticPerfTrace = `LOST 12 events!

 Summary of events:

 web worker (4100), 52 events, 81.2%

   syscall            calls  errors  total       min       avg       max       stddev
                                     (msec)    (msec)    (msec)    (msec)        (%)
   --------------- --------  ------ -------- --------- --------- ---------     ------
   epoll_wait            10      0   900.000     1.000    90.000   200.000     20.10%
   openat                 4      1     2.000     0.100     0.500     1.000      5.00%


 pool (4101), 12 events, 18.8%, 3 minfaults

   syscall            calls  errors  total       min       avg       max       stddev
                                     (msec)    (msec)    (msec)    (msec)        (%)
   --------------- --------  ------ -------- --------- --------- ---------     ------
   openat                 6      2     3.000     0.100     0.500     1.000      5.00%


`
	syntheticOldPerfTrace = `
 Summary of events:

 shop (4100), 4 events, 100.0%

   syscall            calls    total       min       avg       max      stddev
                               (msec)    (msec)    (msec)    (msec)        (%)
   --------------- -------- --------- --------- --------- ---------     ------
   read                   2     4.000     1.000     2.000     3.000     50.00%

`
	syntheticStrace = `% time     seconds  usecs/call     calls    errors syscall
------ ----------- ----------- --------- --------- ----------------
 99.75    2.000000      500000         4           futex
  0.25    0.005000         500        10         3 openat
------ ----------- ----------- --------- --------- ----------------
100.00    2.005000      143214        14         3 total
`
)

func ptr[T any](value T) *T { return &value }

var _ = Describe("system calls", func() {
	counted := func(limit int, reading SyscallReading) *SyscallResult {
		GinkgoHelper()
		source := SyscallSource{Name: "perf trace", Seconds: requested, Read: func(context.Context, int, int) (SyscallReading, error) { return reading, nil }}
		result, err := Syscalls(context.Background(), SyscallOptions{Target: Target{PID: sleeper().Process.Pid, Seconds: 1, Limit: limit}, Sources: []SyscallSource{source}})
		Expect(err).NotTo(HaveOccurred())
		return result
	}

	It("are summed over the threads perf trace lists, ranked by time, waits and all", func() {
		reading, err := parsePerfTrace(syntheticPerfTrace)
		Expect(err).NotTo(HaveOccurred())
		result := counted(10, reading)
		Expect(result.Syscalls).To(Equal([]Syscall{
			{Name: "epoll_wait", Calls: 10, TotalMs: ptr(900.0), AverageMs: ptr(90.0), Errors: ptr(int64(0))},
			{Name: "openat", Calls: 10, TotalMs: ptr(5.0), AverageMs: ptr(0.5), Errors: ptr(int64(3))},
		}))
		Expect(result.Notes).To(HaveExactElements(ContainSubstring("lost 12 events")))
		Expect(result.Caveat).To(ContainSubstring("includes waiting"))
		text := result.Pretty().String()
		Expect(text).To(And(ContainSubstring("includes waiting"), ContainSubstring("epoll_wait"), ContainSubstring("900.000")))
		Expect(counted(1, reading).Notes).To(ContainElement(ContainSubstring("1 more system calls are not listed")))
	})

	It("have no errors, not none, when the tool gives no count of them", func() {
		reading, err := parsePerfTrace(syntheticOldPerfTrace)
		Expect(err).NotTo(HaveOccurred())
		result := counted(10, reading)
		Expect(result.Syscalls).To(Equal([]Syscall{{Name: "read", Calls: 2, TotalMs: ptr(4.0), AverageMs: ptr(2.0)}}))
		data, err := json.Marshal(result)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).To(And(ContainSubstring(`"source":"perf trace"`), ContainSubstring(`"syscalls":[{"name":"read"`), Not(ContainSubstring(`"errors"`)), Not(ContainSubstring(`"functions"`))))
	})

	It("are read from strace, whose blank errors are none", func() {
		Expect(parseStrace(syntheticStrace)).To(Equal([]Syscall{
			{Name: "futex", Calls: 4, TotalMs: ptr(2000.0), Errors: ptr(int64(0))},
			{Name: "openat", Calls: 10, TotalMs: ptr(5.0), Errors: ptr(int64(3))},
		}))
	})

	It("are an error of a summary that is missing or unknown", func() {
		_, err := parsePerfTrace("")
		Expect(err).To(MatchError(ContainSubstring("no summary")))
		_, err = parsePerfTrace(syntheticOldPerfTrace + "   syscall  calls\n   read 1 2\n")
		Expect(err).To(MatchError(ContainSubstring("3 values")))
		_, err = parseStrace("")
		Expect(err).To(MatchError(ContainSubstring("no summary")))
		_, err = parseStrace("% time calls\n")
		Expect(err).To(MatchError(ContainSubstring("columns")))
	})

	It("are counted by strace only with --attach, which says what it does", func() {
		_, err := straceSource(false).Read(context.Background(), os.Getpid(), 1)
		Expect(errors.Is(err, errNeedsAttach)).To(BeTrue())
		Expect(err).To(MatchError(ContainSubstring("stops the process twice at every system call")))
		Expect(explainStrace(errors.New("strace: attach: ptrace(PTRACE_SEIZE, 7): Operation not permitted"))).To(MatchError(ContainSubstring("ptrace_scope")))
	})

	It("are refused where telltale counts none, saying what would", func() {
		_, err := SyscallSources("darwin", true)[0].Read(context.Background(), 42, 1)
		Expect(err).To(MatchError(And(ContainSubstring("needs root"), ContainSubstring("pid == 42"))))
		_, err = SyscallSources("windows", true)[0].Read(context.Background(), 42, 1)
		Expect(err).To(MatchError(errors.ErrUnsupported))
	})
})

var _ = Describe("a tracer", func() {
	// tracer is a shell script to run as one; $1 is the file of its summary.
	tracer := func(body string) string {
		path := filepath.Join(GinkgoT().TempDir(), "tracer")
		Expect(os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700)).To(Succeed())
		return path
	}
	run := func(ctx context.Context, d time.Duration, body string) (string, error) {
		return summarize(ctx, d, tracer(body), func(out string) []string { return []string{out} })
	}

	It("is interrupted for its summary, though it ends itself with the signal as strace does", func() {
		summary, err := run(context.Background(), 300*time.Millisecond, `trap 'echo counted > "$1"; trap - INT; kill -INT $$' INT; while :; do sleep 0.05; done`)
		Expect(err).NotTo(HaveOccurred())
		Expect(summary).To(Equal("counted\n"))
	})

	It("is interrupted, not killed, when the command is", func() {
		letGo := filepath.Join(GinkgoT().TempDir(), "let-go")
		_, err := run(cancelledAfter(300*time.Millisecond), time.Minute, "trap 'touch "+letGo+"; exit 0' INT; while :; do sleep 0.05; done")
		Expect(err).To(MatchError(context.DeadlineExceeded))
		Expect(letGo).To(BeAnExistingFile())
	})

	It("is an error, with what it said, when it cannot trace", func() {
		_, err := run(context.Background(), time.Minute, "echo 'attach: Operation not permitted' >&2; exit 1")
		Expect(err).To(MatchError(And(ContainSubstring("exit status 1"), ContainSubstring("Operation not permitted"))))
	})

	It("is killed, and said to be, when it does not let go", func() {
		pidFile := filepath.Join(GinkgoT().TempDir(), "pid")
		_, err := run(context.Background(), 300*time.Millisecond, "trap '' INT; echo $$ > "+pidFile+"; exec sleep 60")
		Expect(err).To(MatchError(ContainSubstring("was killed")))
		text, err := os.ReadFile(pidFile)
		Expect(err).NotTo(HaveOccurred())
		pid, err := strconv.Atoi(string(text[:len(text)-1]))
		Expect(err).NotTo(HaveOccurred())
		_, err = readCPU(context.Background(), pid)
		Expect(err).To(HaveOccurred(), "the tracer is gone")
	})
})
