// Package goprof is a trace kind that reads the pprof profiles of the Go
// processes of a tree at each checkpoint its host marks: over a process's
// net/http/pprof server or gops agent, or from a -cpuprofile/-memprofile file
// a test binary wrote. It stores each profile as its samples aggregated by
// stack, one record per sample type and stack, and exports them as pprof.
package goprof

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/commons-db/recordstore/sampleframe"
	"github.com/flanksource/telltale/internal/gooverlay"
	"github.com/flanksource/telltale/pkg/agentclient"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/seam"
	"github.com/flanksource/telltale/pkg/tracing/stacks"
	"github.com/flanksource/telltale/pkg/tracing/target"
	"github.com/flanksource/telltale/sdk/protocol"
	"github.com/google/pprof/profile"
	"github.com/google/uuid"
)

// Kind is the name a host registers the kind as.
const Kind = "goprof"

// The sources a profile is read from.
const (
	SourcePProf = "pprof"
	SourceGops  = "gops"
	SourceFile  = "file"
)

// Profiles are the profiles a checkpoint reads.
var Profiles = []string{"cpu", "heap", "allocs", "mutex", "block", "goroutine"}

// GopsCPUSeconds is how long a gops agent profiles CPU for, which it does not
// let its client choose.
const GopsCPUSeconds = 30

// Options are what a capture of a tree's profiles chooses beside its target:
// nothing, as each checkpoint chooses its own profile (CheckpointOptions).
type Options struct{}

// Validate is the static check of the options, which hold nothing to refuse.
func (Options) Validate() error { return nil }

// Params choose the tree whose processes a capture profiles.
type Params struct {
	Target target.Target `json:"target,omitzero"`
	Options
}

func (p Params) Validate() error {
	if p.Target.PID < 0 {
		return fmt.Errorf("pid %d is not a process id", p.Target.PID)
	}
	return p.Options.Validate()
}

func (p Params) root() int {
	if p.Target.PID == 0 {
		return os.Getpid()
	}
	return p.Target.PID
}

// Sample is the record the kind stores: the value one stack holds of one
// sample type of a profile, its frames innermost first.
type Sample struct {
	CheckpointID string         `json:"checkpointId" pretty:"hide" filter:"exact"`
	TakenAt      time.Time      `json:"takenAt" pretty:"label=Taken" sort:"takenAt"`
	Reason       string         `json:"reason,omitempty" filter:"terms"`
	Source       string         `json:"source" filter:"terms"`
	Key          string         `json:"key" pretty:"hide" filter:"exact"`
	PID          int            `json:"pid" pretty:"label=PID" filter:"terms"`
	Profile      string         `json:"profile" filter:"terms"`
	SampleType   string         `json:"sampleType" filter:"terms"`
	Unit         string         `json:"unit"`
	Value        int64          `json:"value" sort:"value"`
	Frames       []stacks.Frame `json:"frames" pretty:"hide"`
	StackHash    string         `json:"stackHash" pretty:"hide" filter:"exact"`
}

// CheckpointParams are what a checkpoint reads: Profile of the process Key
// or PID names, the root when neither does, from Source. A cpu profile over
// pprof runs for Seconds; a gops agent runs it for 30s. A file source reads
// Path, a profile a process that may have exited wrote, recorded under the
// key or pid given. Reason is recorded with the samples.
type CheckpointParams struct {
	Key string `json:"key,omitempty"`
	PID int    `json:"pid,omitempty"`
	CheckpointOptions
	Path   string `json:"path,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// CheckpointOptions are what a user chooses of each checkpoint's profile: its
// source, which profile, and how long a live cpu profile runs. The run
// supplies the reason and the process.
type CheckpointOptions struct {
	Source  string `json:"source" clicky:"title=Source,desc=Process profile source"`
	Profile string `json:"profile" clicky:"title=Profile,desc=Go profile read at each checkpoint"`
	Seconds int    `json:"seconds,omitempty" clicky:"title=Seconds,desc=Duration of a CPU profile window in seconds"`
}

func (p CheckpointParams) Validate() error {
	var errs []error
	if p.Key != "" && p.PID != 0 {
		errs = append(errs, fmt.Errorf("name a process by key %q or pid %d, not both", p.Key, p.PID))
	}
	if p.PID < 0 {
		errs = append(errs, fmt.Errorf("pid %d must not be negative", p.PID))
	}
	if (p.Path != "") != (p.Source == SourceFile) {
		errs = append(errs, errors.New("a path is what a file source, and only it, reads"))
	}
	if p.Source == SourceFile && p.Key == "" && p.PID == 0 {
		errs = append(errs, errors.New("a profile file needs the key or pid of the process that wrote it"))
	}
	return errors.Join(append(errs, p.CheckpointOptions.Validate())...)
}

// Validate is the static check of a checkpoint's profile choice, before the
// run names the process it reads.
func (p CheckpointOptions) Validate() error {
	var errs []error
	if p.Seconds < 0 {
		errs = append(errs, fmt.Errorf("seconds %d must not be negative", p.Seconds))
	}
	if !slices.Contains(Profiles, p.Profile) {
		errs = append(errs, fmt.Errorf("profile %q: expected one of %v", p.Profile, Profiles))
	}
	if p.Seconds != 0 && (p.Profile != "cpu" || p.Source == SourceFile) {
		errs = append(errs, fmt.Errorf("seconds is how long a live cpu profile runs, not a %s %s profile's", p.Source, p.Profile))
	}
	return errors.Join(append(errs, p.validateSource())...)
}

func (p CheckpointOptions) validateSource() error {
	switch p.Source {
	case SourceFile:
	case SourcePProf:
		if p.Profile == "cpu" && p.Seconds == 0 {
			return errors.New("a cpu profile over pprof needs the seconds it runs for")
		}
	case SourceGops:
		if p.Profile != "cpu" && p.Profile != "heap" {
			return fmt.Errorf("a gops agent profiles cpu and heap, not %s", p.Profile)
		}
		if p.Seconds != 0 && p.Seconds != GopsCPUSeconds {
			return fmt.Errorf("a gops agent profiles cpu for %ds, not %ds", GopsCPUSeconds, p.Seconds)
		}
	default:
		return fmt.Errorf("source %q: expected %q, %q or %q", p.Source, SourcePProf, SourceGops, SourceFile)
	}
	return nil
}

// Addresses are where a host finds a process's pprof server and its gops
// agent; a nil one finds none, so that source reads nothing live.
type Addresses struct {
	PProf, Gops stacks.AddressFunc
	Registry    *agentclient.Registry
}

type profiler struct {
	addresses Addresses
	agent     seam.AgentSeam[Params, Sample]
}

func (p profiler) AgentAvailable(probe string, selection target.Target) (bool, error) {
	return p.agent.Available(probe, selection)
}

func (profiler) Params() Params { return Params{} }

func (profiler) Schema() recordresults.ResultType[Sample] {
	return recordresults.ResultType[Sample]{
		Title: "Go profiles", TimeColumn: "takenAt", Follow: true,
		Indexes:       []recordstore.IndexDef{{Columns: []string{"key", "takenAt"}}},
		SearchColumns: []string{"frames"},
	}
}

// Prepare refuses a root that is not running, before the session starts.
func (p profiler) Prepare(ctx dbcontext.Context, params Params, out tracing.Emitter[Sample]) (dbcontext.Context, func() error, error) {
	if params.Target.Seam == target.Overlay {
		return seam.PrepareOverlay(ctx, gooverlay.ProfileEnv, out)
	}
	if params.Target.Seam == target.Agent || params.Target.Seam == target.Self {
		return p.agent.Prepare(ctx, params, out)
	}
	if _, err := stacks.Resolve(ctx, params.root(), "", 0); err != nil {
		return ctx, nil, err
	}
	return ctx, nil, nil
}

// Handle waits for the capture to stop: the kind reads only at checkpoints.
func (p profiler) Handle(ctx dbcontext.Context, params Params, out tracing.Emitter[Sample], _ tracing.Records[Sample]) error {
	if params.Target.Seam == target.Overlay {
		return seam.ServeOverlay(ctx, out, func(raw json.RawMessage) error {
			var report struct {
				PID                 int
				Name, Reason, Error string
				Data                []byte
			}
			if err := json.Unmarshal(raw, &report); err != nil {
				return err
			}
			if report.Error != "" {
				return fmt.Errorf("overlay profile: %s", report.Error)
			}
			parsed, err := profile.ParseData(report.Data)
			if err != nil {
				return err
			}
			head := Sample{CheckpointID: uuid.NewString(), TakenAt: time.Now().UTC(), Reason: report.Reason, Source: "overlay", PID: report.PID, Profile: report.Name}
			for _, row := range Aggregate(head, parsed) {
				out.TryEmit(row)
			}
			return nil
		})
	}
	if params.Target.Seam == target.Agent || params.Target.Seam == target.Self {
		return p.agent.Handle(ctx, params, out)
	}
	<-ctx.Done()
	return nil
}

// NewKind is the goprof kind, reading pprof servers and gops agents at the
// addresses addresses gives; with none it reads only profile files.
func NewKind(addresses Addresses) *tracing.Handler[Params, Sample] {
	return tracing.NewHandler[Params, Sample](newProfiler(addresses), tracing.Capabilities{Live: true}, target.Process, target.Agent, target.Self, target.Overlay).WithTop(topSpec())
}

func newProfiler(addresses Addresses) profiler {
	agent := seam.AgentSeam[Params, Sample]{Probe: Kind, Registry: addresses.Registry, Target: func(p Params) target.Target { return p.Target }, Mutates: func(p Params) bool { return p.Target.AllowMutation }, ArmParams: func(p Params) (json.RawMessage, error) {
		return json.Marshal(map[string]any{"profile": "heap", "mutex": p.Target.AllowMutation, "block": p.Target.AllowMutation})
	}, DecodeBlob: func(blob agentclient.Blob, resource map[string]string) (seam.DecodedBlob[Sample], error) {
		started := time.Now().UTC()
		if blob.Info.ContentType != protocol.ContentTypePprof {
			return seam.DecodedBlob[Sample]{}, fmt.Errorf("unexpected profile content type %s", blob.Info.ContentType)
		}
		pid, err := strconv.Atoi(resource["process.pid"])
		if err != nil {
			return seam.DecodedBlob[Sample]{}, fmt.Errorf("agent process pid: %w", err)
		}
		parsed, err := profile.ParseData(blob.Data)
		if err != nil {
			return seam.DecodedBlob[Sample]{}, fmt.Errorf("parse agent profile: %w", err)
		}
		var request CheckpointParams
		if len(blob.CheckpointParams) > 0 {
			if err := json.Unmarshal(blob.CheckpointParams, &request); err != nil {
				return seam.DecodedBlob[Sample]{}, fmt.Errorf("profile checkpoint params: %w", err)
			}
		}
		rows := Aggregate(Sample{CheckpointID: uuid.NewString(), TakenAt: time.Now().UTC(), Reason: request.Reason, Source: "agent", PID: pid, Profile: blob.Info.Name}, parsed)
		return seam.DecodedBlob[Sample]{Rows: rows, Frame: &sampleframe.Frame{Source: resource["telltale.agent.id"] + "/" + resource["process.pid"] + "/" + blob.Info.Name, StartedAt: started, CompletedAt: time.Now().UTC(), Observed: len(rows)}}, nil
	}}
	return profiler{addresses: addresses, agent: agent}
}
