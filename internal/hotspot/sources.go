package hotspot

import (
	"context"
	"fmt"
	"runtime"
	"strings"

	"github.com/flanksource/telltale/pkg/agentclient"
	"github.com/flanksource/telltale/pkg/tracing/goprof"
	"github.com/flanksource/telltale/pkg/tracing/stacks"
)

// SourceOptions choose the sources a process may be profiled from.
type SourceOptions struct {
	Registry *agentclient.Registry
	// Attach allows the sources that change the process while they profile it.
	Attach bool
}

// Sources are what a local process of language, empty when unknown, is
// profiled from, best first: its telltale agent, what reads its language, then
// the OS's sampler, which reads any process but names only compiled code.
func Sources(options SourceOptions, language string) []Source {
	sources := []Source{agentSource(options.Registry)}
	switch language {
	case RuntimeGo, "":
		sources = append(sources, gopsSource())
	case RuntimeJava:
		sources = append(sources, jfrSource(options.Attach, sharesNamespaces))
	case RuntimeNode:
		sources = append(sources, inspectorSource(options.Attach, sharesNamespaces))
	case RuntimePython:
		sources = append(sources, toolSource(pySpy))
	case RuntimeRuby:
		sources = append(sources, toolSource(rbSpy))
	case RuntimeDotnet:
		sources = append(sources, dotnetSource())
	}
	return append(sources, nativeSource(runtime.GOOS))
}

// dotnetSource says what would read a .NET process, which telltale cannot yet.
func dotnetSource() Source {
	return Source{Name: "dotnet-trace", Seconds: requested, Read: func(_ context.Context, pid, _ int) (Reading, error) {
		return Reading{}, fmt.Errorf("telltale does not read .NET profiles: dotnet-trace collect --process-id %d would name the .NET methods", pid)
	}}
}

func requested(seconds int) int { return seconds }

func agentSource(registry *agentclient.Registry) Source {
	return Source{Name: goprof.SourceAgent, Seconds: requested, Read: func(ctx context.Context, pid, seconds int) (Reading, error) {
		if err := registry.Discover(ctx, ""); err != nil {
			return Reading{}, err
		}
		if registry.ByPID(pid) == nil {
			if err := registry.DiscoverFailure(pid); err != nil {
				return Reading{}, err
			}
			return Reading{}, fmt.Errorf("process %d embeds no telltale agent", pid)
		}
		if !registry.HasProbe(pid, goprof.Kind) {
			return Reading{}, fmt.Errorf("the telltale agent of process %d offers no %s probe", pid, goprof.Kind)
		}
		return cpuTime(ctx, goprof.Addresses{Registry: registry}, pid, goprof.CheckpointOptions{Source: goprof.SourceAgent, Seconds: seconds})
	}}
}

func gopsSource() Source {
	return Source{Name: goprof.SourceGops, Seconds: func(int) int { return goprof.GopsCPUSeconds }, Read: func(ctx context.Context, pid, _ int) (Reading, error) {
		if _, err := stacks.GopsPort(pid); err != nil {
			return Reading{}, err
		}
		return cpuTime(ctx, goprof.Addresses{Gops: stacks.GopsAddress}, pid, goprof.CheckpointOptions{Source: goprof.SourceGops})
	}}
}

func cpuTime(ctx context.Context, addresses goprof.Addresses, pid int, options goprof.CheckpointOptions) (Reading, error) {
	samples, err := goprof.CPUTime(ctx, addresses, pid, options)
	if err != nil {
		return Reading{}, err
	}
	reading := Reading{Basis: BasisCPU, Unit: "nanoseconds"}
	for _, sample := range samples {
		stack := Stack{Value: sample.Value, Frames: make([]Frame, len(sample.Frames))}
		for i, frame := range sample.Frames {
			stack.Frames[i].Frame = frame
		}
		reading.Stacks = append(reading.Stacks, stack)
	}
	return reading, nil
}

const sampleCaveat = "Wall-clock samples of every thread with known idle waits left out, not CPU time: some may be of a thread waiting or ready to run."

// nativeSource is what reads any process on goos: perf on linux, sample on
// darwin.
func nativeSource(goos string) Source {
	if goos == "linux" {
		return perfSource()
	}
	return Source{Name: stacks.TransportNative, Seconds: requested, Read: func(ctx context.Context, pid, seconds int) (Reading, error) {
		sampler, err := stacks.NativeSampler(goos, stacks.NativeOptions{Seconds: seconds})
		if err != nil {
			return Reading{}, err
		}
		dump, err := sampler.Dump(ctx, pid)
		if err != nil {
			return Reading{}, err
		}
		sample, err := stacks.ParseNativeSample(dump.Text)
		if err != nil {
			return Reading{}, err
		}
		var notes []string
		if sample.Unnamed() {
			if err := nameFrames(ctx, sample, pid); err != nil {
				notes = append(notes, fmt.Sprintf("Symbols for %s are unavailable, so its calls are shown by offset: %v", sample.Main.Name, err))
			}
		}
		return nativeReading(sample, notes), nil
	}}
}

// nameFrames names sample's Go calls from the binary pid runs, if it is still
// the one on disk.
func nameFrames(ctx context.Context, sample stacks.NativeSample, pid int) error {
	path, err := executable(ctx, pid)
	if err != nil {
		return err
	}
	return sample.NameGoFrames(path)
}

func nativeReading(sample stacks.NativeSample, notes []string) Reading {
	running, waiting := sample.Running()
	reading := Reading{Basis: BasisWall, Unit: "samples", Caveat: sampleCaveat, Waiting: waiting, Notes: notes}
	for _, sampled := range running {
		stack := Stack{Value: int64(sampled.Samples), Frames: make([]Frame, len(sampled.Frames))}
		for i, frame := range sampled.Frames {
			stack.Frames[i] = nativeFrame(sample.Main, frame)
		}
		reading.Stacks = append(reading.Stacks, stack)
	}
	return reading
}

// nativeFrame is frame, one without a name shown by where it is: its offset
// in the process's own program, which does not move between runs, or its
// address.
func nativeFrame(program stacks.NativeImage, frame stacks.NativeFrame) Frame {
	name := strings.TrimSuffix(frame.Func, ".abi0")
	switch {
	case name != "":
	case program.Holds(frame.Address):
		name = fmt.Sprintf("%s+0x%x", program.Name, frame.Address-program.Load)
	default:
		name = fmt.Sprintf("0x%x", frame.Address)
	}
	return Frame{Frame: stacks.Frame{Func: name, File: frame.File, Line: frame.Line}, Binary: frame.Image, MayWait: stacks.MayBlock(frame.Func)}
}
