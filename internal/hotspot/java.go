package hotspot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/tracing/jfr"
	"github.com/flanksource/telltale/pkg/tracing/jfr/decode"
	"github.com/flanksource/telltale/pkg/tracing/stacks"
)

const jfrCaveat = "Samples by the clock of threads running Java code, not CPU time: garbage collection, the JIT and native code are not in them. The JVM keeps its Flight Recorder loaded, with nothing recording, and the CPU use shown includes starting and stopping the recording."

// stopTime is how long undoing what a source did to a process may take. It
// does not end with the command, which Ctrl-C ends.
const stopTime = 20 * time.Second

// jfrSource records a JVM's execution samples with its own Flight Recorder.
func jfrSource(attach bool, reachable reachableFunc) Source {
	return Source{Name: "jfr", Seconds: requested, Read: func(ctx context.Context, pid, seconds int) (Reading, error) {
		if !attach {
			return Reading{}, needsAttach("name the Java methods", "it starts a Flight Recorder recording in the JVM, which slows it by a few percent until the recording is stopped, and leaves the recorder loaded")
		}
		// The JVM writes the recording to a file for telltale to read.
		if err := reachable(pid, "mnt", "pid"); err != nil {
			return Reading{}, fmt.Errorf("its recording would be written out of reach: %w", err)
		}
		data, err := recordJVM(ctx, pid, seconds)
		if err != nil {
			return Reading{}, err
		}
		profile, err := decode.Decode(data, decode.DecodeOptions{})
		if err != nil {
			return Reading{}, err
		}
		reading := Reading{Basis: BasisWall, Unit: "samples", Caveat: jfrCaveat, Waiting: map[string]int{}}
		for _, sample := range profile.Samples {
			switch {
			case sample.Event != decode.EventCPU:
			case strings.Contains(sample.Stack, "jdk.jfr.internal."):
				reading.Waiting["(the recording itself)"] += int(sample.Samples)
			default:
				reading.Stacks = append(reading.Stacks, Stack{Value: sample.Samples, Frames: leafFirst(sample.Stack, func(name string) stacks.Frame { return stacks.Frame{Func: name} })})
			}
		}
		return reading, nil
	}}
}

// recordJVM is a Flight Recorder recording of pid, seconds long. It is always
// stopped: here, or should this process die, by the JVM itself.
func recordJVM(ctx context.Context, pid, seconds int) (data []byte, err error) {
	dir, err := os.MkdirTemp("", "telltale-profile-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	window := time.Duration(seconds) * time.Second
	// A start cut short may still have started, so it is not ended with ctx.
	starting, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTime)
	defer cancel()
	recording, err := (jfr.NativeRecorder{Dir: dir}).Start(starting, jfr.RecordOptions{
		PID: pid, Engine: jfr.EngineJFR, Settings: "profile", Limit: window + 2*stopTime,
	}, fmt.Sprintf("telltale-profile-%d", os.Getpid()))
	if err != nil {
		return nil, err
	}
	defer func() {
		stopping, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTime)
		defer cancel()
		err = errors.Join(err, recording.Stop(stopping))
	}()
	if err := pause(ctx, window); err != nil {
		return nil, err
	}
	return recording.Dump(ctx)
}

// pause waits for d, or for ctx to end, which is its error.
func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
