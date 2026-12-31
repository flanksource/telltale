package processcapture

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/sqlite"
	"github.com/flanksource/telltale/pkg/tracing/groups"
	"github.com/flanksource/telltale/pkg/tracing/process"
	sdk "github.com/flanksource/telltale/sdk"
)

const benchProcesses, benchChurn, benchFiles = 150, 10, 12

func benchDescriptors(id, tick int) []clickyprocess.Descriptor {
	held := make([]clickyprocess.Descriptor, 0, benchFiles+2)
	for f := range benchFiles {
		name := fmt.Sprintf("/home/runner/work/checkout/packages/module-%d/source-%d.go", id%40, f)
		if f == 0 && id%5 == 0 {
			name = fmt.Sprintf("/home/runner/work/checkout/build/output-%d-%d.o", id, tick)
		}
		held = append(held, clickyprocess.Descriptor{FD: fmt.Sprint(f), Type: "REG", Name: name, Access: "r"})
	}
	if id%10 == 0 {
		held = append(held, clickyprocess.Descriptor{FD: "20", Type: "IPv4", Protocol: "TCP", State: "LISTEN", LocalAddr: fmt.Sprintf("127.0.0.1:%d", 20000+id%1000), Port: 20000 + id%1000, Name: "listen"},
			clickyprocess.Descriptor{FD: "21", Type: "IPv4", Protocol: "TCP", State: "ESTABLISHED", LocalAddr: "127.0.0.1:50000", RemoteAddr: fmt.Sprintf("10.0.0.1:%d", 5000+id%1000), Name: "peer"})
	}
	return held
}

// benchSnapshot is what a Top makes of a busy job at one tick: a tenth of its
// processes are new, and a fifth of them opened another file.
func benchSnapshot(catalog groups.Catalog, at time.Time, tick int, due func(string) bool) groups.Snapshot {
	snapshot := groups.Snapshot{Frame: groups.Frame{SampledAt: at, Tick: int64(tick + 1)}, Descriptors: map[int][]clickyprocess.Descriptor{}, IO: map[int]clickyprocess.Process{}}
	alive := map[string]bool{}
	for id := tick * benchChurn; id < tick*benchChurn+benchProcesses; id++ {
		pid, started, cpu := 1_000_000+id, time.Unix(1_800_000_000+int64(id), 0), float64((id+tick)%100)
		command := fmt.Sprintf("/usr/local/go/pkg/tool/linux_amd64/compile -o /tmp/go-build/b%d/_pkg_.a -trimpath /tmp/go-build/b%d -p example.com/checkout/packages/module-%d -complete -buildid x -goversion go1.27 -c=4 -nolocalimports -importcfg /tmp/go-build/b%d/importcfg", id, id, id%40, id)
		p := process.Observed{Process: clickyprocess.Process{PID: pid, PPID: pid - id%10, Command: command, StartedAt: &started, RSSBytes: uint64(100+id%50+tick%7) << 20, MemoryPercent: 1.5}, IntervalCPUPercent: &cpu}
		alive[process.Key(p.Process)] = true
		snapshot.Observed = append(snapshot.Observed, p)
		if due(process.Key(p.Process)) {
			snapshot.Descriptors[pid] = benchDescriptors(id, tick)
		}
		p.IO = &clickyprocess.ProcessIO{DiskReadBytes: uint64(tick) << 14, DiskWriteBytes: uint64(tick) << 13}
		snapshot.IO[pid] = p.Process
	}
	for _, group := range groups.Classify(snapshot.Observed, groups.ClassifyOptions{Catalog: catalog, Origins: map[string]groups.Origin{}}) {
		snapshot.Frame.Groups = append(snapshot.Frame.Groups, groups.GroupSample{Key: group.Key, ParentKey: group.ParentKey, Name: group.Rule.Name, Kind: group.Rule.Kind, Target: group.Target, PID: group.Anchor.PID, Command: group.Anchor.Command})
		for _, member := range group.Members {
			rate, swap := 16384.0, uint64(0)
			snapshot.Processes = append(snapshot.Processes, groups.ProcessSample{Key: process.Key(member.Process), PID: member.PID, GroupKey: group.Key, Usage: groups.Usage{SwapBytes: &swap, PerSecond: groups.PerSecond{DiskRead: &rate, DiskWrite: &rate}}})
		}
	}
	snapshot.Alive = func(key string) bool { return alive[key] }
	return snapshot
}

func cpuTime(b *testing.B) time.Duration {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		b.Fatal(err)
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

// BenchmarkRecordingTick is what one second of a busy recording costs beside
// reading the operating system.
func BenchmarkRecordingTick(b *testing.B) {
	dir := b.TempDir()
	schemas := recordstore.NewSchemas()
	declared, err := Schemas()
	if err != nil {
		b.Fatal(err)
	}
	declared[1].Options.Indexes, declared[1].Options.TimeColumn = nil, ""
	for _, schema := range declared {
		if err := schemas.Register(schema.Kind, schema.Columns, schema.Options); err != nil {
			b.Fatal(err)
		}
	}
	backend, err := sqlite.Open(sqlite.Options{Path: filepath.Join(dir, "records.sqlite"), Schema: schemas.Kind, SweepInterval: time.Hour})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = backend.Close() }()
	store, err := NewStore(StoreOptions{Backend: backend, Stream: "capture", Mask: sdk.Mask, NoFacetIndex: true})
	if err != nil {
		b.Fatal(err)
	}
	catalog, err := groups.LoadCatalog()
	if err != nil {
		b.Fatal(err)
	}
	run := &capture{store: store, params: Params{Options: Options{Facets: []string{Files, Sockets, "connections"}}}, facets: facetSchedule{every: 5 * time.Second, interval: time.Second}}
	at := time.Unix(1_800_100_000, 0)
	b.ReportAllocs()
	used := cpuTime(b)
	b.ResetTimer()
	for tick := 0; tick < b.N; tick++ {
		now := at.Add(time.Duration(tick) * time.Second)
		run.facets.begin(now, false)
		if err := run.record(context.Background(), benchSnapshot(catalog, now, tick, run.facets.due), false); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64((cpuTime(b)-used).Microseconds())/1000/float64(b.N)*60, "cpu-ms/min")
	if err := backend.Close(); err != nil {
		b.Fatal(err)
	}
	var size int64
	if err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		size += info.Size()
		return err
	}); err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(size)/float64(b.N)*60, "bytes/min")
}
