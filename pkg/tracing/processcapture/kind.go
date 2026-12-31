package processcapture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/recordresults"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/groups"
	"github.com/flanksource/telltale/pkg/tracing/process"
	"github.com/flanksource/telltale/pkg/tracing/target"
)

type Options struct {
	process.Options
	Environment *process.EnvironmentParams `json:"environment,omitempty" clicky:"desc=Which environment variables to record of each process"`
	Facets      []string                   `json:"facets,omitempty" clicky:"desc=What to record that a process has open: files or sockets or connections; empty records none"`
	Catalog     string                     `json:"catalog,omitempty" clicky:"desc=YAML file with rules that sort processes into tools beside the built-in ones; empty takes groups.yaml of the config directories"`
	Net         bool                       `json:"net,omitempty" clicky:"desc=Read the network bytes of each process with nettop on macOS; costs over a core"`
}

type Params struct {
	Options
	Target target.Target `json:"target,omitzero"`
}

func (p Params) Validate() error {
	if err := p.Options.Validate(); err != nil {
		return err
	}
	if p.Target.PID < 0 {
		return fmt.Errorf("invalid process pid %d", p.Target.PID)
	}
	for i, facet := range p.Facets {
		if !slices.Contains([]string{Files, Sockets, "connections"}, facet) || slices.Contains(p.Facets[:i], facet) {
			return fmt.Errorf("invalid or repeated process facet %q: expected files, sockets or connections", facet)
		}
	}
	return nil
}

func (p Params) root() int {
	if p.Target.Seam == target.Host {
		return 0
	}
	if p.Target.PID == 0 {
		return os.Getpid()
	}
	return p.Target.PID
}

// KindOptions are what the host of the kind decides, not who starts a capture.
type KindOptions struct {
	Dumpers process.TransportLister
	// PIDs captures these processes in place of the target, such as those of a
	// target.Cgroup, until the capture is stopped.
	PIDs func() (map[int]bool, error)
	// Mask replaces secrets in every text of a process before it is stored:
	// its command and what is read off that, its folder, and the names of what it
	// has open. It is given commands of up to process.MaxCommandBytes, and may
	// look for values of up to MaxSecretBytes. Only commands, and what is read off
	// them, are masked, with logger.StripSecretsFromCommand, when it is nil.
	Mask func(string) string
	// FacetsEvery reads what a process has open when it is first seen, then this
	// often, and at the capture's end. Zero reads it at every tick.
	FacetsEvery time.Duration
	// NoFacetIndex stores the facets without the indexes by time and by
	// process, for a store that is only read by sequence number.
	NoFacetIndex bool
	// FailedTicks ends the capture once this many readings in a row have failed
	// (ErrReadings). Zero ends it at the first.
	FailedTicks int
}

type collector struct {
	sampler *process.Sampler
	options KindOptions
}
type captureKey struct{}
type capture struct {
	mu       sync.Mutex
	store    *Store
	top      *groups.Top
	params   Params
	root     int
	rootGone bool
	dumpers  process.TransportLister
	facets   facetSchedule
	outage   outage
}

func (collector) Params() Params { return Params{} }
func (collector) Schema() recordresults.ResultType[Identity] {
	return recordresults.ResultType[Identity]{Title: "Processes", TimeColumn: "firstObservedAt", KeyColumn: "key", OnConflict: recordstore.OnConflictReplace,
		Hierarchy: &recordresults.HierarchyColumns{ID: "key", Parent: "parentKey"}, SearchColumns: []string{"name", "command"}}
}

func (c collector) Prepare(ctx dbcontext.Context, params Params, _ tracing.Emitter[Identity]) (dbcontext.Context, func() error, error) {
	backend, err := tracing.CaptureBackend(ctx)
	if err != nil {
		return ctx, nil, err
	}
	store, err := NewStore(StoreOptions{Backend: backend, Stream: tracing.StreamOf(ctx), Mask: c.options.Mask, NoFacetIndex: c.options.NoFacetIndex})
	if err != nil {
		return ctx, nil, err
	}
	options, err := c.topOptions(params, store)
	if err != nil {
		return ctx, nil, err
	}
	run := &capture{store: store, params: params, root: options.RootPID, dumpers: c.options.Dumpers,
		facets: facetSchedule{every: c.options.FacetsEvery, interval: options.Interval}, outage: outage{allowed: c.options.FailedTicks, interval: options.Interval}}
	options.DescriptorsDue = run.facets.due
	top, err := groups.NewTop(ctx, c.sampler, options)
	if err != nil {
		return ctx, nil, err
	}
	run.top = top
	if err := run.outage.tolerate(run.observe(ctx, false)); err != nil {
		top.Close()
		return ctx, nil, err
	}
	if run.rootGone {
		top.Close()
		return ctx, nil, fmt.Errorf("process %d is not running", run.root)
	}
	return ctx.WithValue(captureKey{}, run), func() error { top.Close(); return store.Close(context.WithoutCancel(ctx)) }, nil
}

func (c collector) topOptions(params Params, store *Store) (groups.TopOptions, error) {
	interval, err := params.interval()
	if err != nil {
		return groups.TopOptions{}, err
	}
	options := groups.TopOptions{All: true, Interval: interval, Net: params.Net, SkipDescriptors: len(params.Facets) == 0, Mask: store.mask.command}
	catalog := params.Catalog
	if c.options.PIDs != nil {
		if params.Target.Seam == target.Host || params.Target.PID != 0 {
			return groups.TopOptions{}, fmt.Errorf("%w: this capture follows the processes its host picks", target.ErrInvalidTarget)
		}
		options.PIDs = pidsUntilGone(c.options.PIDs)
	} else {
		options.RootPID = params.root()
		if catalog == "" {
			if catalog, err = groups.CatalogFile(); err != nil {
				return groups.TopOptions{}, err
			}
		}
	}
	var paths []string
	if catalog != "" {
		paths = append(paths, catalog)
	}
	options.Catalog, err = groups.LoadCatalog(paths...)
	return options, err
}

// pidsUntilGone reads a group that must exist at first. Once it is removed,
// all its processes have ended, which the recording outlives.
func pidsUntilGone(read func() (map[int]bool, error)) func() (map[int]bool, error) {
	seen := false
	return func() (map[int]bool, error) {
		pids, err := read()
		if errors.Is(err, os.ErrNotExist) && !errors.Is(err, target.ErrUnsupportedSeam) {
			if seen {
				return nil, nil
			}
			return nil, fmt.Errorf("%w: %w", target.ErrInvalidTarget, err)
		}
		seen = seen || err == nil
		return pids, err
	}
}

// interval is a second unless the params say otherwise.
func (p Params) interval() (time.Duration, error) {
	if p.Interval == "" {
		return time.Second, nil
	}
	return time.ParseDuration(p.Interval)
}

// untilTick is how long until the next whole interval of the clock: captures
// that share a sampler wake together, and share one listing of the host.
func untilTick(now time.Time, interval time.Duration) time.Duration {
	return now.Truncate(interval).Add(interval).Sub(now)
}

func (collector) Handle(ctx dbcontext.Context, params Params, records tracing.Emitter[Identity], _ tracing.Records[Identity]) error {
	run := ctx.Value(captureKey{}).(*capture)
	interval, err := params.interval()
	if err != nil {
		return err
	}
	defer func() {
		if failed := run.outage.message(); failed != "" {
			records.Warn(failed)
		}
	}()
	timer := time.NewTimer(untilTick(time.Now(), interval))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return run.finish(context.WithoutCancel(ctx))
		case <-timer.C:
			err := run.observe(ctx, false)
			if err != nil && ctx.Err() != nil {
				return run.finish(context.WithoutCancel(ctx))
			}
			if err := run.outage.tolerate(err); err != nil {
				if errors.Is(err, ErrReadings) {
					err = errors.Join(err, run.flush(ctx))
				}
				return err
			}
			run.mu.Lock()
			gone := run.rootGone
			run.mu.Unlock()
			if gone {
				return nil
			}
			timer.Reset(untilTick(time.Now(), interval))
		}
	}
}

func (collector) Checkpoint(ctx dbcontext.Context, _ Params, _ tracing.Emitter[Identity]) error {
	return ctx.Value(captureKey{}).(*capture).observe(ctx, false)
}

// NewKind records one process table, resource deltas, and a wide metrics table.
func NewKind(sampler *process.Sampler, options KindOptions) *tracing.Handler[Params, Identity] {
	facets := recordresults.ResultType[FacetEvent]{Title: "Process facets", Follow: true}
	if !options.NoFacetIndex {
		facets.TimeColumn, facets.Indexes = "observedAt", facetIndexes
	}
	return tracing.NewHandler[Params, Identity](collector{sampler: sampler, options: options}, tracing.Capabilities{Live: true}, target.Process, target.Host).WithResults(
		tracing.NewResultTable("facets", facets),
		tracing.NewResultTable("metrics", recordresults.ResultType[MetricRow]{Title: "Process metrics", TimeColumn: "observedAt", Dynamic: true, Follow: true, Indexes: []recordstore.IndexDef{{Columns: []string{"entity", "observedAt"}}}, Views: []recordresults.ResultView{latestMetricsView()}}),
	).WithTop(topSpec())
}

func (s *Store) Close(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.backend.AppendBatch(ctx, recordstore.Batch{ID: s.stream + "-close", Atomic: true, Producer: recordstore.Producer{Instance: s.stream, Seq: s.tick + 1}, Entries: []recordstore.BatchEntry{
		{Op: recordstore.BatchSeal, Stream: s.stream + "-facets"}, {Op: recordstore.BatchSeal, Stream: s.stream + "-metrics"},
	}})
	return err
}
