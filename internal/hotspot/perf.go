package hotspot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/flanksource/telltale/pkg/tracing/stacks"
)

// perfRate is how many times a second of CPU time perf samples each thread.
const perfRate = 199

// perfSource samples any process on linux with perf. Its cpu-clock event is a
// timer that runs only while a thread is on a CPU, and needs no hardware
// counter, which virtual machines rarely have.
func perfSource() Source {
	return Source{Name: "perf", Seconds: requested, Read: func(ctx context.Context, pid, seconds int) (reading Reading, err error) {
		host, err := readPerfHost()
		if err != nil {
			return Reading{}, err
		}
		if err := host.refusal(); err != nil {
			return Reading{}, err
		}
		perf, err := exec.LookPath("perf")
		if err != nil {
			return Reading{}, fmt.Errorf("perf is not on PATH: install the linux-tools package for kernel %s: %w", host.kernel, err)
		}
		// The maps are gone with the process, which may exit while sampled.
		program, err := readProgram(pid)
		if err != nil {
			return Reading{}, err
		}
		defer func() { err = errors.Join(err, program.close()) }()
		script, err := recordPerf(ctx, perf, pid, seconds)
		if err != nil {
			return Reading{}, host.explain(err)
		}
		samples, err := parsePerfScript(script)
		if err != nil {
			return Reading{}, err
		}
		return perfReading(samples, program, host), nil
	}}
}

// recordPerf records pid for seconds and is the samples as perf script
// prints them.
func recordPerf(ctx context.Context, perf string, pid, seconds int) (script string, err error) {
	dir, err := os.MkdirTemp("", "telltale-profile-")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	data := filepath.Join(dir, "perf.data")
	if _, err := runTool(ctx, perf, "record", "--quiet", "--event", "cpu-clock", "--freq", strconv.Itoa(perfRate), "-g",
		"--pid", strconv.Itoa(pid), "--output", data, "--", "sleep", strconv.Itoa(seconds)); err != nil {
		return "", err
	}
	return runTool(ctx, perf, "script", "--input", data, "--no-inline", "--fields", "comm,pid,tid,event,ip,sym,dso")
}

// perfSample is one sample of perf script: the event that took it, and its
// calls, innermost first.
type perfSample struct {
	event string
	calls []stacks.NativeFrame
}

var (
	perfHeader = regexp.MustCompile(`^\S.*\s\d+(?:/\d+)?\s+(\S+):\s*$`)
	perfCall   = regexp.MustCompile(`^\s+([0-9a-f]+) (.+) \((.+)\)$`)
)

const (
	perfUnknown = "[unknown]"
	perfDeleted = " (deleted)"
)

// parsePerfScript reads what perf script prints of comm, pid, tid, event, ip,
// sym and dso: per sample a line of the first four, a line per call, and an
// empty one. A line it does not know is an error.
func parsePerfScript(text string) ([]perfSample, error) {
	var samples []perfSample
	open := false
	for number, line := range strings.Split(text, "\n") {
		switch {
		case strings.TrimSpace(line) == "":
			open = false
		case strings.HasPrefix(line, "#"):
		case !open:
			header := perfHeader.FindStringSubmatch(line)
			if header == nil {
				return nil, fmt.Errorf("perf script line %d: unknown sample %q", number+1, line)
			}
			samples, open = append(samples, perfSample{event: header[1]}), true
		default:
			call, err := parsePerfCall(line)
			if err != nil {
				return nil, fmt.Errorf("perf script line %d: %w", number+1, err)
			}
			sample := &samples[len(samples)-1]
			sample.calls = append(sample.calls, call)
		}
	}
	return samples, nil
}

func parsePerfCall(line string) (stacks.NativeFrame, error) {
	// A replaced binary is listed as "/path (deleted)", in the brackets of dso.
	path := strings.Replace(line, perfDeleted+")", "\x00)", 1)
	call := perfCall.FindStringSubmatch(path)
	if call == nil {
		return stacks.NativeFrame{}, fmt.Errorf("unknown call %q", line)
	}
	address, err := strconv.ParseUint(call[1], 16, 64)
	if err != nil {
		return stacks.NativeFrame{}, fmt.Errorf("call %q: %w", line, err)
	}
	frame := stacks.NativeFrame{Func: call[2], Image: strings.Replace(call[3], "\x00", perfDeleted, 1), Address: address}
	if frame.Func == perfUnknown {
		frame.Func = ""
	}
	if frame.Image == perfUnknown {
		frame.Image = ""
	}
	return frame, nil
}

// perfReading is samples by the stacks they were in. It names Go calls perf
// could not, and drops the names of a binary that is not the one running.
func perfReading(samples []perfSample, program *runningProgram, host perfHost) Reading {
	reading := Reading{Basis: BasisCPU, Unit: "samples"}
	userOnly := false
	for _, sample := range samples {
		if strings.HasSuffix(sample.event, ":u") {
			userOnly = true
		}
		if len(sample.calls) == 0 {
			sample.calls = []stacks.NativeFrame{{}}
		}
		stack := Stack{Value: 1, Frames: make([]Frame, len(sample.calls))}
		for i, call := range sample.calls {
			stack.Frames[i] = perfFrame(program.name(call, i == 0))
		}
		reading.Stacks = append(reading.Stacks, stack)
	}
	reading.Notes = program.notes()
	if userOnly {
		reading.Notes = append(reading.Notes, fmt.Sprintf("Time in the kernel is not in the samples: perf_event_paranoid is %d; 1 or less, or CAP_PERFMON, adds it.", host.paranoid))
	}
	return reading
}

func perfFrame(call stacks.NativeFrame) Frame {
	name := strings.TrimSuffix(call.Func, ".abi0")
	switch {
	case name != "":
	case call.Image == "" && call.Address == 0:
		name = "(no stack)"
	default:
		name = fmt.Sprintf("0x%x", call.Address)
	}
	return Frame{Frame: stacks.Frame{Func: name, File: call.File, Line: call.Line}, Binary: filepath.Base(call.Image)}
}

// perfHost is what decides whether this process may use perf.
type perfHost struct {
	kernel   string
	paranoid int
	// capable is CAP_PERFMON or CAP_SYS_ADMIN, which perf_event_paranoid does
	// not limit.
	capable bool
	// filtered is a seccomp filter, as container runtimes put on a process.
	filtered bool
}

const (
	paranoidFile = "/proc/sys/kernel/perf_event_paranoid"
	capSysAdmin  = 21
	capPerfmon   = 38
)

func readPerfHost() (perfHost, error) {
	paranoid, err := os.ReadFile(paranoidFile)
	if errors.Is(err, os.ErrNotExist) {
		return perfHost{}, fmt.Errorf("the kernel has no perf events: %w", err)
	}
	if err != nil {
		return perfHost{}, err
	}
	release, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return perfHost{}, err
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return perfHost{}, err
	}
	return parsePerfHost(string(paranoid), string(release), string(status))
}

func parsePerfHost(paranoid, release, status string) (perfHost, error) {
	level, err := strconv.Atoi(strings.TrimSpace(paranoid))
	if err != nil {
		return perfHost{}, fmt.Errorf("%s: %w", paranoidFile, err)
	}
	effective, err := statusMask(status, "CapEff")
	if err != nil {
		return perfHost{}, err
	}
	seccomp, err := statusMask(status, "Seccomp")
	if err != nil {
		return perfHost{}, err
	}
	return perfHost{
		kernel: strings.TrimSpace(release), paranoid: level,
		capable: effective&(1<<capSysAdmin|1<<capPerfmon) != 0, filtered: seccomp != 0,
	}, nil
}

// statusMask is a hexadecimal field of a /proc/<pid>/status.
func statusMask(status, field string) (uint64, error) {
	for _, line := range strings.Split(status, "\n") {
		if value, ok := strings.CutPrefix(line, field+":"); ok {
			mask, err := strconv.ParseUint(strings.TrimSpace(value), 16, 64)
			if err != nil {
				return 0, fmt.Errorf("process status %s: %w", field, err)
			}
			return mask, nil
		}
	}
	return 0, fmt.Errorf("process status has no %s", field)
}

// refusal is why the kernel lets this process sample no other, known without
// trying: above 2, a setting of Debian's and Ubuntu's kernels, it refuses
// every process without the capability.
func (h perfHost) refusal() error {
	if h.paranoid <= 2 || h.capable {
		return nil
	}
	return fmt.Errorf("perf is limited to processes with CAP_PERFMON: kernel.perf_event_paranoid is %d; sysctl kernel.perf_event_paranoid=2 allows your own processes, 1 their time in the kernel too", h.paranoid)
}

// explain adds to perf's own error what on this host may be its cause.
func (h perfHost) explain(err error) error {
	message := err.Error()
	if !strings.Contains(message, "Operation not permitted") && !strings.Contains(message, "Permission denied") && !strings.Contains(message, "limited") && !strings.Contains(message, "No permission") {
		return err
	}
	if strings.Contains(message, "/tracing") {
		return fmt.Errorf("%w (system calls are read from the kernel's tracepoints, which only root can unless /sys/kernel/tracing is mounted readable)", err)
	}
	if h.filtered {
		return fmt.Errorf("%w (a seccomp filter is on this process, as in a container: its profile must allow perf_event_open, or the container needs CAP_PERFMON)", err)
	}
	return fmt.Errorf("%w (kernel.perf_event_paranoid is %d; another user's process also needs CAP_PERFMON and CAP_SYS_PTRACE)", err, h.paranoid)
}
