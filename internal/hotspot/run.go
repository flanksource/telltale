package hotspot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/tracing/process/starttime"
	"github.com/flanksource/telltale/pkg/tracing/stacks"
)

// Reader is one way to read R of a process.
type Reader[R interface{ about() (string, []string) }] struct {
	Name string
	// Seconds is how long it reads for when asked for requested.
	Seconds func(requested int) int
	// Read reads pid, or says why it cannot.
	Read func(ctx context.Context, pid, seconds int) (R, error)
}

// about are a reading's caveat and notes, which its Run has.
func (r Reading) about() (string, []string) { return r.Caveat, r.Notes }

// Target is the process a run reads and how.
type Target struct {
	PID int
	// Seconds is how long a source that lets its caller choose reads for.
	Seconds int
	// Limit is how many rows are kept.
	Limit int
	// Started is told each source before it is tried.
	Started func(source string, seconds int)
}

func (t Target) validate() error {
	switch {
	case t.PID < 1 || t.PID > math.MaxInt32:
		return fmt.Errorf("%d is not a pid", t.PID)
	case t.Seconds < 1:
		return fmt.Errorf("profile for at least 1 second, not %d", t.Seconds)
	case t.Limit < 1:
		return fmt.Errorf("limit %d must be positive", t.Limit)
	}
	return nil
}

// Run is how a process was read: from which source, and why no better one.
type Run struct {
	PID         int       `json:"pid"`
	Source      string    `json:"source"`
	Runtime     string    `json:"runtime,omitempty"`
	Caveat      string    `json:"caveat,omitempty"`
	Unavailable []Refusal `json:"unavailable,omitempty"`
	StartedAt   time.Time `json:"startedAt"`
	Seconds     int       `json:"seconds"`
	// CPUPercent is the CPU the OS charged the process while it was read,
	// 100 per core; absent when it could not be read, as CPUError says.
	CPUPercent *float64 `json:"cpuPercent,omitempty"`
	CPUError   string   `json:"cpuError,omitempty"`
	Notes      []string `json:"notes,omitempty"`
}

// read reads one process from the first of sources that can, keeping why each
// before it could not. None is an error with every reason.
func read[R interface{ about() (string, []string) }](ctx context.Context, target Target, sources func(runtime string) []Reader[R]) (Run, R, error) {
	var none R
	if err := target.validate(); err != nil {
		return Run{}, none, err
	}
	if _, err := stacks.Resolve(ctx, target.PID, "", 0); err != nil {
		return Run{}, none, err
	}
	runtime, err := detectRuntime(ctx, target.PID)
	run := Run{PID: target.PID, Runtime: runtime}
	var why []error
	if err != nil {
		run.Unavailable = append(run.Unavailable, Refusal{Source: "runtime", Reason: err.Error()})
	}
	for _, source := range sources(runtime) {
		run.Source, run.Seconds, run.StartedAt = source.Name, source.Seconds(target.Seconds), time.Now().UTC()
		before, beforeErr := readCPU(ctx, target.PID)
		if target.Started != nil {
			target.Started(source.Name, run.Seconds)
		}
		reading, err := readWithin(ctx, source, target.PID, run.Seconds)
		if ctx.Err() != nil {
			// A source cut short may also say what it could not undo.
			return Run{}, none, cmp.Or(err, ctx.Err())
		}
		if err != nil {
			run.Unavailable = append(run.Unavailable, Refusal{Source: source.Name, Reason: err.Error()})
			why = append(why, fmt.Errorf("%s: %w", source.Name, err))
			continue
		}
		run.measure(ctx, before, beforeErr)
		run.Caveat, run.Notes = reading.about()
		return run, reading, nil
	}
	return Run{}, none, fmt.Errorf("no source can profile process %d: %w", target.PID, errors.Join(why...))
}

// answerTime is how long a source may take beside the time it reads for,
// such as to name what it sampled, before it counts as not answering.
const answerTime = 30 * time.Second

func readWithin[R interface{ about() (string, []string) }](ctx context.Context, source Reader[R], pid, seconds int) (R, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second+answerTime)
	defer cancel()
	return source.Read(ctx, pid, seconds)
}

func readCPU(ctx context.Context, pid int) (clickyprocess.CPUSample, error) {
	started, err := starttime.Of(pid)
	if err != nil {
		return clickyprocess.CPUSample{}, err
	}
	usage, err := clickyprocess.ReadUsage(ctx, pid)
	if err != nil {
		return clickyprocess.CPUSample{}, err
	}
	return clickyprocess.CPUSample{At: time.Now(), Process: clickyprocess.Process{PID: pid, StartedAt: &started, CPUTime: usage.CPUTime}}, nil
}

// measure sets the CPU the process used since before, or why it is unknown.
func (r *Run) measure(ctx context.Context, before clickyprocess.CPUSample, beforeErr error) {
	after, err := readCPU(ctx, r.PID)
	if err = errors.Join(beforeErr, err); err == nil {
		r.CPUPercent, err = clickyprocess.IntervalCPUPercent(&before, after)
		if err == nil && r.CPUPercent == nil {
			err = fmt.Errorf("process %d exited and another took its pid", r.PID)
		}
	}
	if err != nil {
		r.CPUError = err.Error()
	}
}
