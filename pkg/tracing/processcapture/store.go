package processcapture

import (
	"context"
	"fmt"
	"hash/maphash"
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/metrics"
	"github.com/flanksource/commons-db/recordstore/sampleframe"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/groups"
	"github.com/flanksource/telltale/pkg/tracing/process"
)

const Kind = "process"
const FacetsTable = "process_facets"
const MetricsTable = "process_metrics"

// maxValueBytes cuts what one identity holds, such as a linker's command line,
// so that a page of identities stays small.
const maxValueBytes = 8 << 10

type Identity struct {
	Key              string                   `json:"key"`
	ParentKey        string                   `json:"parentKey,omitempty"`
	PID              int                      `json:"pid" filter:"terms"`
	PPID             int                      `json:"ppid" filter:"terms"`
	Name             string                   `json:"name"`
	Command          string                   `json:"command"`
	CWD              string                   `json:"cwd,omitempty"`
	StartedAt        time.Time                `json:"startedAt"`
	FirstObservedAt  time.Time                `json:"firstObservedAt"`
	ExitedAt         *time.Time               `json:"exitedAt,omitempty"`
	Environment      map[string]string        `json:"environment,omitempty"`
	Tags             map[string]string        `json:"tags,omitempty"`
	EnvironmentError string                   `json:"environmentError,omitempty"`
	Groups           []GroupInfo              `json:"groups,omitempty"`
	StackTransports  []process.StackTransport `json:"stackTransports,omitempty"`
	// PeakCPUPercent and PeakRSSBytes are the highest readings of the whole
	// capture. They are exact once the process or the capture has ended, and
	// until then may lag the metrics (peakEvery).
	PeakCPUPercent *float64 `json:"peakCpuPercent,omitempty"`
	PeakRSSBytes   uint64   `json:"peakRssBytes,omitempty"`
	tracing.Truncation
}

type GroupInfo struct {
	Key          string         `json:"key"`
	ParentKey    string         `json:"parentKey,omitempty"`
	Name         string         `json:"name"`
	Kind         string         `json:"kind"`
	Target       string         `json:"target,omitempty"`
	PID          int            `json:"pid"`
	Command      string         `json:"command,omitempty"`
	Context      groups.Context `json:"context"`
	Origin       groups.Origin  `json:"origin"`
	SkipAncestry bool           `json:"skipAncestry,omitempty"`
}

type Observation struct {
	At        time.Time
	Tick      int64
	Processes []Identity
	// Changed are known processes that run another command than they did.
	Changed []Identity
	Facets  []FacetObservation
	Metrics []metrics.Sample
	// Final is the capture's last observation, which stores every peak.
	Final bool
}

type StoreOptions struct {
	Backend recordstore.BatchAppender
	Stream  string
	// Mask replaces secrets in every text before it is stored (KindOptions.Mask).
	Mask func(string) string
	// NoFacetIndex is KindOptions.NoFacetIndex.
	NoFacetIndex bool
}

type Store struct {
	metricSeq int64
	mu        sync.Mutex
	backend   recordstore.BatchAppender
	stream    string
	metrics   *metrics.DynamicMetricTable
	facets    *FacetState
	schemas   []recordstore.KindSchema
	tick      int64
	// identities are the processes that have not exited, as last stored.
	identities map[string]Identity
	peaks      map[string]peak
	commands   map[string]command
	seed       maphash.Seed
	mask       *maskCache
}

func NewStore(options StoreOptions) (*Store, error) {
	if options.Backend == nil {
		return nil, fmt.Errorf("process capture requires an atomic batch backend")
	}
	if err := recordstore.ValidateStream(options.Stream); err != nil {
		return nil, err
	}
	table, err := metricTable()
	if err != nil {
		return nil, err
	}
	schemas, err := Schemas()
	if err != nil {
		return nil, err
	}
	if options.NoFacetIndex {
		schemas[1].Options.Indexes, schemas[1].Options.TimeColumn = nil, ""
	}
	frames, err := sampleframe.Schema(Kind + "_frames")
	if err != nil {
		return nil, err
	}
	return &Store{schemas: []recordstore.KindSchema{schemas[0], schemas[1], frames}, backend: options.Backend, stream: options.Stream, metrics: table, facets: NewFacetState(), identities: map[string]Identity{}, peaks: map[string]peak{}, commands: map[string]command{}, seed: maphash.MakeSeed(), mask: newMaskCache(options.Mask)}, nil
}

func metricTable() (*metrics.DynamicMetricTable, error) {
	return metrics.NewDynamicMetricTable(metrics.TableOptions{Kind: MetricsTable, Metrics: []metrics.Definition{
		{Name: "cpuPercent", Unit: "percent"}, {Name: "rssBytes", Unit: "bytes"}, {Name: "memoryPercent", Unit: "percent"},
		{Name: "diskReadBytes", Unit: "bytes", Counter: true}, {Name: "diskWriteBytes", Unit: "bytes", Counter: true},
		{Name: "openFiles"}, {Name: "receivingSockets"}, {Name: "connectionsIn"}, {Name: "connectionsOut"}, {Name: "connectionsUnknown"},
		{Name: "diskReadBps", Unit: "Bps"}, {Name: "diskWriteBps", Unit: "Bps"}, {Name: "netRxBps", Unit: "Bps"}, {Name: "netTxBps", Unit: "Bps"},
		{Name: "swapBytes", Unit: "bytes"}, {Name: "compressedBytes", Unit: "bytes"},
	}})
}

var facetIndexes = []recordstore.IndexDef{{Columns: []string{"process", "facet", "entity", "tick"}}}

func Schemas() ([]recordstore.KindSchema, error) {
	identity, err := query.ColumnsFor(reflect.TypeFor[Identity]())
	if err != nil {
		return nil, err
	}
	facets, err := query.ColumnsFor(reflect.TypeFor[FacetEvent]())
	if err != nil {
		return nil, err
	}
	table, err := metricTable()
	if err != nil {
		return nil, err
	}
	return []recordstore.KindSchema{
		{Kind: Kind, Columns: identity, Options: recordstore.KindOptions{Key: "key", OnConflict: recordstore.OnConflictReplace, TimeColumn: "firstObservedAt"}},
		{Kind: FacetsTable, Columns: facets, Options: recordstore.KindOptions{TimeColumn: "observedAt", Indexes: facetIndexes}},
		table.Schema(),
	}, nil
}

func (s *Store) Apply(ctx context.Context, o Observation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if o.At.IsZero() || o.Tick != s.tick+1 {
		return fmt.Errorf("process observation must advance tick %d to %d with a timestamp", s.tick, s.tick+1)
	}
	batch := recordstore.Batch{ID: fmt.Sprintf("%s-%d", s.stream, o.Tick), Atomic: true, Producer: recordstore.Producer{Instance: s.stream, Seq: o.Tick}, Schemas: s.schemas}
	peaks, err := s.raisePeaks(o)
	if err != nil {
		return err
	}
	commands := maps.Clone(s.commands)
	identities, rows, err := s.processRows(o, peaks, commands)
	if err != nil {
		return err
	}
	batch.Entries = append(batch.Entries, recordstore.BatchEntry{Op: recordstore.BatchAppend, Kind: Kind, Stream: s.stream, Rows: rows})
	next := s.facets.clone()
	counts := map[string]map[string]any{}
	events := []recordstore.Row{}
	for _, facet := range o.Facets {
		if _, ok := identities[facet.Process]; !ok {
			return fmt.Errorf("facets reference unknown process %q", facet.Process)
		}
		facet.At, facet.Tick = o.At, o.Tick
		facet.Descriptors = s.mask.descriptors(facet.Descriptors)
		changes := next.diff(facet)
		if facet.Complete || facet.Unread {
			counts[facet.Process] = next.counts(facet)
		}
		for _, change := range changes {
			row, err := recordstore.EncodeRow(change)
			if err != nil {
				return err
			}
			events = append(events, row)
		}
	}
	batch.Entries = append(batch.Entries, recordstore.BatchEntry{Op: recordstore.BatchAppend, Kind: FacetsTable, Stream: s.stream + "-facets", Rows: events})
	source := metrics.DynamicMetricSource{Table: s.metrics, Stream: s.stream + "-metrics"}
	frame, err := recordstore.EncodeRow(sampleframe.Frame{ID: fmt.Sprintf("%s-%d", s.stream, o.Tick), Source: s.stream, Result: "metrics", Tick: o.Tick, StartedAt: o.At, CompletedAt: o.At, AfterSeq: s.metricSeq, ToSeq: s.metricSeq + int64(len(o.Metrics)), Observed: len(o.Metrics), Retained: len(o.Metrics)})
	if err != nil {
		return err
	}
	batch.Entries = append(batch.Entries, recordstore.BatchEntry{Op: recordstore.BatchAppend, Kind: s.schemas[2].Kind, Stream: s.stream + "-frames", Rows: []recordstore.Row{frame}})
	samples := slices.Clone(o.Metrics)
	for i := range samples {
		if _, ok := identities[samples[i].Entity]; !ok {
			return fmt.Errorf("metrics reference unknown process %q", samples[i].Entity)
		}
		samples[i].At, samples[i].Tick = o.At, o.Tick
		values := map[string]any{}
		maps.Copy(values, samples[i].Values)
		samples[i].Values = values
		maps.Copy(samples[i].Values, counts[samples[i].Entity])
	}
	if _, err := source.Append(ctx, metrics.AppendOptions{Backend: s.backend, Batch: batch, Samples: samples}); err != nil {
		return err
	}
	s.identities, s.facets, s.peaks, s.commands, s.tick = identities, next, peaks, commands, o.Tick
	for _, process := range o.Processes {
		if process.ExitedAt != nil {
			delete(s.identities, process.Key)
			delete(s.peaks, process.Key)
			delete(s.commands, process.Key)
		}
	}
	s.mask.turn()
	s.metricSeq += int64(len(samples))
	return nil
}

// processRows are the rows of the processes that started, exited, or have
// another command or a higher peak to store, and the identities they leave.
func (s *Store) processRows(o Observation, peaks map[string]peak, commands map[string]command) (map[string]Identity, []recordstore.Row, error) {
	identities := maps.Clone(s.identities)
	var changed []string
	for _, process := range o.Processes {
		if process.Key == "" || process.PID <= 0 || process.FirstObservedAt.IsZero() {
			return nil, nil, fmt.Errorf("process identity requires key, pid and first observation time")
		}
		previous, known := identities[process.Key]
		switch {
		case !known:
			identities[process.Key] = s.mask.identity(process)
			digest := s.digest(process.Command)
			commands[process.Key] = command{seen: digest, stored: digest}
		case previous.PID != process.PID:
			return nil, nil, fmt.Errorf("process identity %s changed pid", process.Key)
		case process.ExitedAt != nil:
			exited := *process.ExitedAt
			previous.ExitedAt = &exited
			identities[process.Key] = previous
		default:
			continue
		}
		changed = append(changed, process.Key)
	}
	for _, process := range o.Changed {
		held, known := identities[process.Key]
		if !known {
			return nil, nil, fmt.Errorf("changed command of unknown process %q", process.Key)
		}
		commands[process.Key] = s.changeCommand(commands[process.Key], held, process)
	}
	for key := range identities {
		if !slices.Contains(changed, key) && (peaks[key].due(o) || commands[key].due(o)) {
			changed = append(changed, key)
		}
	}
	rows := make([]recordstore.Row, 0, len(changed))
	for _, key := range changed {
		held, identity := commands[key].store(identities[key], o.At)
		commands[key] = held
		if reached, ok := peaks[key]; ok {
			identity.PeakCPUPercent, identity.PeakRSSBytes = reached.cpu, reached.rss
			peaks[key] = reached.store(o.At)
		}
		identities[key] = identity
		row, err := recordstore.EncodeRow(identity)
		if err != nil {
			return nil, nil, err
		}
		rows = append(rows, tracing.TruncateRow(row, maxValueBytes))
	}
	return identities, rows, nil
}
