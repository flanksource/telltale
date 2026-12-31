package processcapture

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/commons-db/recordstore/metrics"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/groups"
	"github.com/flanksource/telltale/pkg/tracing/process"
)

type MetricRow struct {
	Entity             string    `json:"entity" filter:"exact"`
	At                 time.Time `json:"observedAt"`
	Tick               int64     `json:"tick"`
	CPUPercent         *float64  `json:"cpuPercent" pretty:"unit=percent"`
	RSSBytes           uint64    `json:"rssBytes" pretty:"unit=bytes"`
	MemoryPercent      float64   `json:"memoryPercent" pretty:"unit=percent"`
	DiskReadBytes      *uint64   `json:"diskReadBytes" pretty:"unit=bytes"`
	DiskWriteBytes     *uint64   `json:"diskWriteBytes" pretty:"unit=bytes"`
	OpenFiles          *int      `json:"openFiles"`
	ReceivingSockets   *int      `json:"receivingSockets"`
	ConnectionsIn      *int      `json:"connectionsIn"`
	ConnectionsOut     *int      `json:"connectionsOut"`
	ConnectionsUnknown *int      `json:"connectionsUnknown"`
	DiskReadBps        *float64  `json:"diskReadBps" pretty:"unit=Bps"`
	DiskWriteBps       *float64  `json:"diskWriteBps" pretty:"unit=Bps"`
	NetRxBps           *float64  `json:"netRxBps" pretty:"unit=Bps"`
	NetTxBps           *float64  `json:"netTxBps" pretty:"unit=Bps"`
	SwapBytes          *uint64   `json:"swapBytes" pretty:"unit=bytes"`
	CompressedBytes    *uint64   `json:"compressedBytes" pretty:"unit=bytes"`
}

// lastReading is how long the reading at a capture's end may take: who stops it
// is waiting.
const lastReading = 2 * time.Second

// observe reads and records one tick; final is the capture's last.
func (r *capture) observe(ctx context.Context, final bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.facets.begin(time.Now(), final)
	reading := ctx
	if final {
		var cancel context.CancelFunc
		reading, cancel = context.WithTimeout(ctx, lastReading)
		defer cancel()
	}
	snapshot, err := r.top.Snapshot(reading)
	if err != nil {
		return err
	}
	return r.record(ctx, snapshot, final)
}

func (r *capture) record(ctx context.Context, snapshot groups.Snapshot, final bool) error {
	o := Observation{At: snapshot.Frame.SampledAt, Tick: r.store.tick + 1}
	// A process may have no command while it starts or ends.
	snapshot.Observed = slices.DeleteFunc(snapshot.Observed, func(p process.Observed) bool { return strings.TrimSpace(p.Command) == "" })
	keys := map[int]string{}
	for _, p := range snapshot.Observed {
		keys[p.PID] = process.Key(p.Process)
	}
	r.rootGone = r.root != 0 && keys[r.root] == ""
	o.Final = final || r.rootGone
	var started, changed []process.Observed
	for _, p := range snapshot.Observed {
		if _, known := r.store.identities[keys[p.PID]]; !known {
			started = append(started, p)
		} else if r.store.commandChanged(keys[p.PID], p) {
			changed = append(changed, p)
		}
	}
	o.Processes, o.Changed = r.identify(ctx, snapshot, keys, started), r.identify(ctx, snapshot, keys, changed)
	usage := map[string]groups.Usage{}
	for _, p := range snapshot.Processes {
		usage[p.Key] = p.Usage
	}
	for _, p := range snapshot.Observed {
		key := keys[p.PID]
		o.Metrics = append(o.Metrics, metrics.Sample{Entity: key, Values: metricValues(p, snapshot.IO[p.PID], usage[key])})
		if len(r.params.Facets) > 0 {
			held, complete := snapshot.Descriptors[p.PID]
			o.Facets = append(o.Facets, FacetObservation{Process: key, Complete: complete, Unread: !complete && r.facets.stands(key), Descriptors: held, Enabled: r.params.Facets})
			if complete {
				r.facets.done(key)
			}
		}
	}
	// A process that is no longer among those selected may have been
	// reparented: only one missing from the whole host has exited.
	for key, identity := range r.store.identities {
		if !snapshot.Alive(key) {
			identity.ExitedAt = &o.At
			o.Processes = append(o.Processes, identity)
			o.Facets = append(o.Facets, FacetObservation{Process: key, Exited: true})
			r.facets.forget(key)
		}
	}
	if err := r.store.Apply(ctx, o); err != nil {
		return fmt.Errorf("%w: %w", errStore, err)
	}
	return nil
}

// identify reads what the processes picked of snapshot are, as they are now.
func (r *capture) identify(ctx context.Context, snapshot groups.Snapshot, keys map[int]string, picked []process.Observed) []Identity {
	if len(picked) == 0 {
		return nil
	}
	var listed []clickyprocess.Process
	var pids []int
	for _, p := range picked {
		listed, pids = append(listed, p.Process), append(pids, p.PID)
	}
	startup := clickyprocess.NewSnapshot(listed)
	startup.PopulateWorkingDirectories(ctx, pids)
	tags, paths := groupingTags(snapshot), groupPaths(snapshot)
	identities := make([]Identity, 0, len(picked))
	for _, p := range picked {
		key := keys[p.PID]
		initial, _ := startup.Get(p.PID)
		fields := strings.Fields(r.store.mask.command(p.Command))
		identity := Identity{Key: key, ParentKey: keys[p.PPID], PID: p.PID, PPID: p.PPID, Name: filepath.Base(fields[0]), Command: p.Command, CWD: initial.CWD,
			FirstObservedAt: snapshot.Frame.SampledAt, StartedAt: snapshot.Frame.SampledAt, Tags: tags[key], Groups: paths[key]}
		if p.StartedAt != nil {
			identity.StartedAt = *p.StartedAt
		}
		if r.dumpers != nil {
			identity.StackTransports = r.dumpers.Transports(p.PID)
		}
		r.readEnvironment(ctx, &identity)
		identities = append(identities, identity)
	}
	return identities
}

func (r *capture) readEnvironment(ctx context.Context, identity *Identity) {
	if r.params.Environment == nil {
		return
	}
	environment, err := clickyprocess.Environment(ctx, identity.PID, clickyprocess.EnvironmentOptions{Keys: r.params.Environment.Keys, Prefixes: r.params.Environment.Prefixes})
	if err != nil {
		identity.EnvironmentError = err.Error()
		return
	}
	identity.Environment = tracing.MaskEnvironment(environment)
}

// metricValues are p's readings of one tick; one that could not be read is nil.
func metricValues(p process.Observed, reading clickyprocess.Process, usage groups.Usage) map[string]any {
	values := map[string]any{"rssBytes": p.RSSBytes, "memoryPercent": p.MemoryPercent, "cpuPercent": orNil(p.IntervalCPUPercent), "diskReadBytes": nil, "diskWriteBytes": nil,
		"diskReadBps": orNil(usage.DiskRead), "diskWriteBps": orNil(usage.DiskWrite), "netRxBps": orNil(usage.NetRx), "netTxBps": orNil(usage.NetTx),
		"swapBytes": orNil(usage.SwapBytes), "compressedBytes": orNil(usage.CompressedBytes)}
	if reading.IO != nil {
		values["diskReadBytes"], values["diskWriteBytes"] = reading.IO.DiskReadBytes, reading.IO.DiskWriteBytes
	}
	return values
}

func orNil[T any](value *T) any {
	if value == nil {
		return nil
	}
	return *value
}

func groupPaths(snapshot groups.Snapshot) map[string][]GroupInfo {
	byKey := map[string]groups.GroupSample{}
	for _, g := range snapshot.Frame.Groups {
		byKey[g.Key] = g
	}
	paths := map[string][]GroupInfo{}
	for _, p := range snapshot.Processes {
		for key := p.GroupKey; key != ""; {
			g, ok := byKey[key]
			if !ok {
				break
			}
			paths[p.Key] = append(paths[p.Key], GroupInfo{Key: g.Key, ParentKey: g.ParentKey, Name: g.Name, Kind: g.Kind, Target: g.Target, PID: g.PID, Command: g.Command, Context: g.Context, Origin: g.Origin, SkipAncestry: g.SkipAncestry})
			key = g.ParentKey
		}
	}
	return paths
}

func groupingTags(snapshot groups.Snapshot) map[string]map[string]string {
	byGroup := map[string]groups.GroupSample{}
	for _, group := range snapshot.Frame.Groups {
		byGroup[group.Key] = group
	}
	result := map[string]map[string]string{}
	for _, p := range snapshot.Processes {
		g := byGroup[p.GroupKey]
		result[p.Key] = map[string]string{"group": g.Key, "groupParent": g.ParentKey, "groupName": g.Name, "groupKind": g.Kind, "groupPID": strconv.Itoa(g.PID), "groupCommand": g.Command, "target": g.Target,
			"owner": p.Origin.Owner, "scope": p.Origin.Scope, "source": p.Origin.Source, "service": p.Origin.Service,
			"repo": g.Context.Repo, "branch": g.Context.Branch, "cwd": g.Context.CWD, "agent": g.Context.Agent, "session": g.Context.Session, "workspace": g.Context.Workspace, "surface": g.Context.Surface}
	}
	return result
}
