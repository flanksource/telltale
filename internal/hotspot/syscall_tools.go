package hotspot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// perfTraceSource counts system calls from the kernel's tracepoints, without
// stopping the process.
func perfTraceSource() SyscallSource {
	return SyscallSource{Name: "perf trace", Seconds: requested, Read: func(ctx context.Context, pid, seconds int) (SyscallReading, error) {
		host, err := readPerfHost()
		if err != nil {
			return SyscallReading{}, err
		}
		if err := host.refusal(); err != nil {
			return SyscallReading{}, err
		}
		path, err := exec.LookPath("perf")
		if err != nil {
			return SyscallReading{}, fmt.Errorf("perf is not on PATH: install the linux-tools package for kernel %s: %w", host.kernel, err)
		}
		summary, err := summarize(ctx, time.Duration(seconds)*time.Second, path, func(out string) []string {
			return []string{"trace", "--summary", "--pid", strconv.Itoa(pid), "--output", out}
		})
		if err != nil {
			return SyscallReading{}, host.explain(err)
		}
		return parsePerfTrace(summary)
	}}
}

// straceSource counts system calls by stopping the process at each.
func straceSource(attach bool) SyscallSource {
	return SyscallSource{Name: "strace", Seconds: requested, Read: func(ctx context.Context, pid, seconds int) (SyscallReading, error) {
		if !attach {
			return SyscallReading{}, needsAttach("count them without tracepoints", "strace stops the process twice at every system call, which can slow it many times over until it detaches")
		}
		path, err := exec.LookPath("strace")
		if err != nil {
			return SyscallReading{}, fmt.Errorf("strace is not on PATH: %w", err)
		}
		// Without -w it sums the CPU time in calls, which leaves waiting out.
		summary, err := summarize(ctx, time.Duration(seconds)*time.Second, path, func(out string) []string {
			return []string{"-c", "-w", "-f", "-o", out, "-p", strconv.Itoa(pid)}
		})
		if err != nil {
			return SyscallReading{}, explainStrace(err)
		}
		calls, err := parseStrace(summary)
		return SyscallReading{Calls: calls, Notes: []string{"strace stopped the process at every call, so it ran slower than it does by itself."}}, err
	}}
}

func explainStrace(err error) error {
	if !strings.Contains(err.Error(), "Operation not permitted") {
		return err
	}
	return fmt.Errorf("%w (tracing a process that is not a child needs CAP_SYS_PTRACE or kernel.yama.ptrace_scope=0; in a container the seccomp profile must also allow ptrace)", err)
}

// summarize runs a tracer for d and is the summary it writes to the file its
// args name when it is interrupted.
func summarize(ctx context.Context, d time.Duration, path string, args func(out string) []string) (summary string, err error) {
	dir, err := os.MkdirTemp("", "telltale-profile-")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	out := filepath.Join(dir, "summary.txt")
	if err := traceFor(ctx, d, path, args(out)...); err != nil {
		return "", err
	}
	text, err := os.ReadFile(out)
	if err != nil {
		return "", fmt.Errorf("%s wrote no summary: %w", filepath.Base(path), err)
	}
	return string(text), nil
}

// traceFor runs a tracer for d, or until ctx or the process it traces ends,
// and interrupts it, which has it let go of the process. How it exits after
// that is not an error: strace ends itself with the signal it was sent. Should
// this process die, the kernel interrupts it.
func traceFor(ctx context.Context, d time.Duration, path string, args ...string) error {
	// The kernel watches for the death of the thread that starts the tracer.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name := filepath.Base(path)
	var stderr bytes.Buffer
	cmd := exec.Command(path, args...)
	cmd.Stderr, cmd.SysProcAttr = &stderr, interruptedWithParent()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(stderr.String()))
		}
		return ctx.Err()
	case <-time.After(d):
	case <-ctx.Done():
	}
	// It may have exited by itself since: then there is nobody to interrupt.
	if err := cmd.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("interrupt %s: %w", name, err)
	}
	select {
	case <-done:
		return ctx.Err()
	case <-time.After(detachTime):
	}
	err := cmd.Process.Kill()
	<-done
	return errors.Join(ctx.Err(), fmt.Errorf("%s did not let go of the process within %s of being interrupted, and was killed: the kernel detaches it", name, detachTime), err)
}

var (
	traceThread = regexp.MustCompile(`^ .+ \(\d+\), \d+ events, `)
	traceLost   = regexp.MustCompile(`^LOST (\d+) events!`)
)

// parsePerfTrace reads the summary of perf trace: per thread, a table of its
// calls. perf had no errors column before it was added to the table, which a
// call then has no errors of, rather than none.
func parsePerfTrace(text string) (SyscallReading, error) {
	var reading SyscallReading
	summary := false
	var columns []string
	var lost int64
	for number, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0:
			columns = nil
		case traceLost.MatchString(line):
			count, err := strconv.ParseInt(traceLost.FindStringSubmatch(line)[1], 10, 64)
			if err != nil {
				return SyscallReading{}, fmt.Errorf("perf trace line %d: %w", number+1, err)
			}
			lost += count
		case strings.Contains(line, "Summary of events:"):
			summary = true
		case !summary, traceThread.MatchString(line), strings.HasPrefix(fields[0], "(msec"), strings.HasPrefix(fields[0], "---"):
		case fields[0] == "syscall":
			columns = fields
		case columns != nil:
			call, err := parseTraceCall(columns, fields)
			if err != nil {
				return SyscallReading{}, fmt.Errorf("perf trace line %d %q: %w", number+1, line, err)
			}
			reading.Calls = append(reading.Calls, call)
		default:
			return SyscallReading{}, fmt.Errorf("perf trace line %d: unknown line %q", number+1, line)
		}
	}
	if !summary {
		return SyscallReading{}, errors.New("perf trace wrote no summary of events")
	}
	if lost > 0 {
		reading.Notes = append(reading.Notes, fmt.Sprintf("perf lost %d events, so calls are missing from the counts.", lost))
	}
	return reading, nil
}

func parseTraceCall(columns, fields []string) (Syscall, error) {
	if len(fields) != len(columns) {
		return Syscall{}, fmt.Errorf("%d values for the columns %v", len(fields), columns)
	}
	call := Syscall{Name: fields[0]}
	var errs []error
	for i, column := range columns {
		switch column {
		case "calls":
			count, err := strconv.ParseInt(fields[i], 10, 64)
			call.Calls, errs = count, append(errs, err)
		case "errors":
			count, err := strconv.ParseInt(fields[i], 10, 64)
			call.Errors, errs = &count, append(errs, err)
		case "total":
			total, err := strconv.ParseFloat(fields[i], 64)
			call.TotalMs, errs = &total, append(errs, err)
		}
	}
	if !slices.Contains(columns, "calls") {
		errs = append(errs, errors.New("no calls column"))
	}
	return call, errors.Join(errs...)
}

// parseStrace reads the summary of strace -c, whose errors column is blank for
// a call without any.
func parseStrace(text string) ([]Syscall, error) {
	var calls []Syscall
	header, body := false, false
	for number, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0, strings.HasPrefix(line, "System call usage summary"):
		case fields[0] == "%":
			if want := "% time seconds usecs/call calls errors syscall"; strings.Join(fields, " ") != want {
				return nil, fmt.Errorf("strace line %d: columns %q, want %q", number+1, line, want)
			}
			header = true
		case strings.HasPrefix(fields[0], "---"):
			body = header && !body // the rule under the header opens it, the next ends it
		case !header:
			return nil, fmt.Errorf("strace line %d: unknown line %q", number+1, line)
		case !body: // the totals
		case len(fields) != 5 && len(fields) != 6:
			return nil, fmt.Errorf("strace line %d: unknown call %q", number+1, line)
		default:
			seconds, secondsErr := strconv.ParseFloat(fields[1], 64)
			count, countErr := strconv.ParseInt(fields[3], 10, 64)
			var failed int64
			var failedErr error
			if len(fields) == 6 {
				failed, failedErr = strconv.ParseInt(fields[4], 10, 64)
			}
			if err := errors.Join(secondsErr, countErr, failedErr); err != nil {
				return nil, fmt.Errorf("strace line %d %q: %w", number+1, line, err)
			}
			total := seconds * 1000
			calls = append(calls, Syscall{Name: fields[len(fields)-1], Calls: count, TotalMs: &total, Errors: &failed})
		}
	}
	if !header {
		return nil, errors.New("strace wrote no summary")
	}
	return calls, nil
}
