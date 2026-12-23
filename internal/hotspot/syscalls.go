package hotspot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/flanksource/clicky/api"
)

const syscallCaveat = "Time in a call includes waiting in it, so a call that blocks, such as epoll_wait or futex, may lead without using CPU. One that has not returned by the end is not counted."

// Syscall is what a process did of one system call. What its source does not
// give is absent.
type Syscall struct {
	Name      string   `json:"name"`
	Calls     int64    `json:"calls"`
	TotalMs   *float64 `json:"totalMs,omitempty"`
	AverageMs *float64 `json:"averageMs,omitempty"`
	Errors    *int64   `json:"errors,omitempty"`
}

// SyscallReading are the system calls a source counted.
type SyscallReading struct {
	Calls []Syscall
	Notes []string
}

func (r SyscallReading) about() (string, []string) { return syscallCaveat, r.Notes }

// SyscallSource counts system calls.
type SyscallSource = Reader[SyscallReading]

// SyscallResult is the system calls a process made, by the time in them.
type SyscallResult struct {
	Run
	Syscalls []Syscall `json:"syscalls"`
}

// SyscallOptions choose the process Syscalls reads and how.
type SyscallOptions struct {
	Target
	Sources []SyscallSource
}

// Syscalls counts the system calls of one process.
func Syscalls(ctx context.Context, options SyscallOptions) (*SyscallResult, error) {
	run, reading, err := read(ctx, options.Target, func(string) []SyscallSource { return options.Sources })
	if err != nil {
		return nil, err
	}
	calls := summed(reading.Calls)
	slices.SortFunc(calls, func(a, b Syscall) int {
		return cmp.Or(compareAbsent(b.TotalMs, a.TotalMs), cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Name, b.Name))
	})
	if rest := len(calls) - options.Limit; rest > 0 {
		calls = calls[:options.Limit]
		run.Notes = append(run.Notes, fmt.Sprintf("%d more system calls are not listed: --limit lists more.", rest))
	}
	return &SyscallResult{Run: run, Syscalls: calls}, nil
}

// compareAbsent orders an absent value before every other.
func compareAbsent(a, b *float64) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return cmp.Compare(*a, *b)
}

// summed adds up the rows of one call, which a source may have by thread, and
// averages it. A value one of its rows lacks is absent from the sum.
func summed(rows []Syscall) []Syscall {
	var calls []Syscall
	index := map[string]int{}
	for _, row := range rows {
		at, seen := index[row.Name]
		if !seen {
			index[row.Name] = len(calls)
			calls = append(calls, row)
			continue
		}
		call := &calls[at]
		call.Calls += row.Calls
		call.TotalMs, call.Errors = sum(call.TotalMs, row.TotalMs), sum(call.Errors, row.Errors)
	}
	for i := range calls {
		if call := &calls[i]; call.TotalMs != nil && call.Calls > 0 {
			average := *call.TotalMs / float64(call.Calls)
			call.AverageMs = &average
		}
	}
	return calls
}

func sum[N int64 | float64](a, b *N) *N {
	if a == nil || b == nil {
		return nil
	}
	total := *a + *b
	return &total
}

// SyscallSources are what counts system calls on goos, best first. attach
// allows strace, which slows the process.
func SyscallSources(goos string, attach bool) []SyscallSource {
	switch goos {
	case "linux":
		return []SyscallSource{perfTraceSource(), straceSource(attach)}
	case "darwin":
		return []SyscallSource{{Name: "dtrace", Seconds: requested, Read: func(_ context.Context, pid, _ int) (SyscallReading, error) {
			return SyscallReading{}, fmt.Errorf("on macOS only dtrace counts system calls, and it needs root and a System Integrity Protection that allows it; telltale does not run it. As root: dtrace -n 'syscall:::entry /pid == %d/ { @[probefunc] = count(); }'", pid)
		}}}
	}
	return []SyscallSource{{Name: "syscalls", Seconds: requested, Read: func(context.Context, int, int) (SyscallReading, error) {
		return SyscallReading{}, fmt.Errorf("%w: telltale counts no system calls on %s", errors.ErrUnsupported, goos)
	}}}
}

// Pretty is the source used, then the system calls ranked by the time in them.
func (r SyscallResult) Pretty() api.Text {
	t := r.heading()
	if len(r.Syscalls) == 0 {
		return t.NewLine().NewLine().Append("No system call returned while the process was watched.")
	}
	return t.NewLine().NewLine().Append("System calls by the time in them", "font-bold").NewLine().Add(api.NewTableFrom(r.Syscalls))
}

func (Syscall) Columns() []api.ColumnDef {
	return []api.ColumnDef{
		api.Column("totalMs").Label("Total ms").Build(), api.Column("averageMs").Label("Average ms").Build(),
		api.Column("calls").Label("Calls").Build(), api.Column("errors").Label("Errors").Build(), api.Column("name").Label("System call").Build(),
	}
}

func (s Syscall) Row() map[string]any {
	total, average, failed := "—", "—", "—"
	if s.TotalMs != nil {
		total = fmt.Sprintf("%.3f", *s.TotalMs)
	}
	if s.AverageMs != nil {
		average = fmt.Sprintf("%.3f", *s.AverageMs)
	}
	if s.Errors != nil {
		failed = strconv.FormatInt(*s.Errors, 10)
	}
	return map[string]any{"totalMs": total, "averageMs": average, "calls": strconv.FormatInt(s.Calls, 10), "errors": failed, "name": s.Name}
}
