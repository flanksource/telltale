package goprof

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/recordstore/sampleframe"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

// SourceAgent is the telltale agent a process embeds, which CPUTime reads a
// profile from beside the sources a checkpoint does.
const SourceAgent = "agent"

// cpuSampleType is the sample type of a CPU profile that holds CPU time; its
// other one counts samples.
const cpuSampleType = "cpu"

// CPUTime is the CPU time each stack of pid used in one profile, taken now
// from its telltale agent (SourceAgent) or its gops agent (SourceGops), and
// stored nowhere. An agent profiles for seconds, a gops agent for
// GopsCPUSeconds. A process that used no CPU has no samples.
func CPUTime(ctx context.Context, addresses Addresses, pid int, options CheckpointOptions) (samples []Sample, err error) {
	params := Params{Target: target.Target{Seam: target.Process, PID: pid}}
	if options.Source == SourceAgent {
		params.Target.Seam = target.Agent
	}
	options.Profile = "cpu"
	raw, err := json.Marshal(CheckpointParams{CheckpointOptions: options, PID: pid})
	if err != nil {
		return nil, err
	}
	collected := &collector{}
	p := newProfiler(addresses)
	prepared, release, err := p.Prepare(dbcontext.New().Wrap(tracing.WithCheckpointParams(ctx, raw)), params, collected)
	if err != nil {
		return nil, err
	}
	if release != nil {
		defer func() { err = errors.Join(err, release()) }()
	}
	if err := p.Checkpoint(prepared, params, collected); err != nil {
		return nil, err
	}
	for _, sample := range collected.samples {
		if sample.SampleType == cpuSampleType {
			samples = append(samples, sample)
		}
	}
	return samples, nil
}

// collector keeps the samples of one reading in memory.
type collector struct{ samples []Sample }

func (c *collector) EmitFrame(_ context.Context, _ sampleframe.Frame, samples []Sample) error {
	c.samples = append(c.samples, samples...)
	return nil
}

func (*collector) Emit(context.Context, Sample) error {
	return fmt.Errorf("a %s reading is emitted as one frame", Kind)
}
func (*collector) TryEmit(Sample) bool                       { return false }
func (*collector) Report(any)                                {}
func (*collector) Warn(string)                               {}
func (*collector) Describe(string, ...query.SessionMetadata) {}
func (*collector) Export(string, string)                     {}
