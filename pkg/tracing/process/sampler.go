package process

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
)

// reuseWithin is how old a listing a capture may be handed instead of a new
// one: shorter than MinInterval, so no capture ever sees one listing twice.
const reuseWithin = 200 * time.Millisecond

// cpuWindow is the shortest gap a CPU% is rated over: linux ps reports CPU
// time in whole seconds.
const cpuWindow = time.Second

// Sampler lists the host's processes for the captures that share it, so the
// tree and samples captures of one root cost one listing per tick.
type Sampler struct {
	mu       sync.Mutex
	listed   *clickyprocess.Snapshot
	listedAt time.Time
	rates    *cpuRates
	running  *listing
	timeout  time.Duration
	discover func(context.Context, clickyprocess.SnapshotOptions) (*clickyprocess.Snapshot, error)
}

func NewSampler() *Sampler {
	return &Sampler{rates: newCPURates(), timeout: listTimeout, discover: clickyprocess.Discover}
}

// Observed is a process at a listing and the CPU% it used over its latest
// window of at least cpuWindow; nil until that window has passed.
type Observed struct {
	clickyprocess.Process
	IntervalCPUPercent *float64
}

// ErrList is a listing of the host's processes that failed. Its text may hold
// the command line of any of them.
var ErrList = errors.New("list processes")

// Selection picks processes of a listing: Root and every one under it, or
// those PIDs names, asked once the listing is taken; every process on the host
// when it is zero.
type Selection struct {
	Root int
	PIDs func() (map[int]bool, error)
}

func (s Selection) of(listed *clickyprocess.Snapshot) ([]clickyprocess.Process, error) {
	switch {
	case s.PIDs != nil:
		pids, err := s.PIDs()
		if err != nil {
			return nil, err
		}
		processes := make([]clickyprocess.Process, 0, len(pids))
		for _, pid := range slices.Sorted(maps.Keys(pids)) {
			if p, ok := listed.Get(pid); ok {
				processes = append(processes, p)
			}
		}
		return processes, nil
	case s.Root != 0:
		return listed.Subtree(s.Root), nil
	}
	return listed.All(), nil
}

// Listing is the processes a Selection picked of the host's, and when they
// were listed.
type Listing struct {
	Processes []Observed
	At        time.Time
	listed    *clickyprocess.Snapshot
}

// Alive reports whether the process key was running anywhere on the host.
func (l Listing) Alive(key string) bool {
	pid, err := ParseKey(key)
	if err != nil {
		return false
	}
	p, ok := l.listed.Get(pid)
	return ok && Key(p) == key
}

// Observe is what selection picks of a listing taken within reuseWithin of
// now, each with its CPU%. A root that is not running picks no processes. A
// listing that takes longer than listTimeout has failed.
func (s *Sampler) Observe(ctx context.Context, selection Selection) (Listing, error) {
	if err := s.list(ctx); err != nil {
		return Listing{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	processes, err := selection.of(s.listed)
	if err != nil {
		return Listing{}, err
	}
	cpu, err := s.rates.observe(processes, s.listedAt)
	if err != nil {
		return Listing{}, err
	}
	result := Listing{Processes: make([]Observed, 0, len(processes)), At: s.listedAt, listed: s.listed}
	for _, p := range processes {
		result.Processes = append(result.Processes, Observed{Process: p, IntervalCPUPercent: cpu[Key(p)]})
	}
	return result, nil
}

// cpuRates holds each process's CPU baseline across listings, by Key, so a
// rate spans at least cpuWindow however often the host is listed.
type cpuRates struct {
	baselines map[string]cpuBaseline
}

// cpuBaseline is the observation the next rate is measured from, the rate of
// the last window that completed, and the listing it was last observed at.
type cpuBaseline struct {
	sample     clickyprocess.CPUSample
	percent    *float64
	observedAt time.Time
}

func newCPURates() *cpuRates { return &cpuRates{baselines: map[string]cpuBaseline{}} }

// observe is the CPU% of each process listed at at, by Key: nil until a
// window of cpuWindow has passed since its first observation, then the rate
// of its latest complete window. A zombie's or an exiting process's is nil: ps may
// already report its CPU time as 0. A process observed again at the same listing
// keeps the CPU% it had.
func (r *cpuRates) observe(processes []clickyprocess.Process, at time.Time) (map[string]*float64, error) {
	cpu := make(map[string]*float64, len(processes))
	var errs []error
	for _, p := range processes {
		key, current := Key(p), clickyprocess.CPUSample{Process: p, At: at}
		baseline, ok := r.baselines[key]
		switch {
		case ok && baseline.observedAt.Equal(at):
		case !ok || p.Status == "zombie" || p.Status == "exiting" || !sameProcess(baseline.sample.Process, p):
			baseline = cpuBaseline{sample: current}
		case at.Sub(baseline.sample.At) >= cpuWindow:
			percent, err := clickyprocess.IntervalCPUPercent(&baseline.sample, current)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			baseline = cpuBaseline{sample: current, percent: percent}
		}
		baseline.observedAt = at
		r.baselines[key], cpu[key] = baseline, baseline.percent
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("rate process cpu: %w", errors.Join(errs...))
	}
	return cpu, nil
}

// forget drops the baselines of processes no longer listed.
func (r *cpuRates) forget(listed []clickyprocess.Process) {
	alive := make(map[string]bool, len(listed))
	for _, p := range listed {
		alive[Key(p)] = true
	}
	for key := range r.baselines {
		if !alive[key] {
			delete(r.baselines, key)
		}
	}
}

// sameProcess reports whether two observations sharing a Key are one live
// process. ps gives the start to the second, so a pid reused within the
// second its first holder started has an equal start; a process's CPU time
// never falls, so one that fell is that new holder, or a task darwin tore
// down before ps listed it as a zombie.
func sameProcess(previous, current clickyprocess.Process) bool {
	if current.CPUTime < previous.CPUTime {
		return false
	}
	return previous.StartedAt == nil || current.StartedAt == nil || previous.StartedAt.Equal(*current.StartedAt)
}

// Key identifies a process across ticks, and tells apart two processes that
// held one pid: its pid and the second it started. A process whose start is
// unknown is keyed by its pid alone.
func Key(p clickyprocess.Process) string {
	if p.StartedAt == nil {
		return strconv.Itoa(p.PID)
	}
	return strconv.Itoa(p.PID) + "@" + strconv.FormatInt(p.StartedAt.Unix(), 10)
}

// ParseKey is the pid a Key names.
func ParseKey(key string) (int, error) {
	pid, _, _ := strings.Cut(key, "@")
	parsed, err := strconv.Atoi(pid)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("process key %q is not <pid>@<start>", key)
	}
	return parsed, nil
}

// name is the base name of the program p runs.
func name(command string) string {
	program, _, _ := strings.Cut(strings.TrimSpace(command), " ")
	return filepath.Base(program)
}
