package processcapture

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/commons-db/recordstore/metrics"
	"github.com/flanksource/commons-db/recordstore/sqlite"
	"github.com/flanksource/telltale/pkg/tracing/groups"
	"github.com/flanksource/telltale/pkg/tracing/process"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func openRecords(dir string) *sqlite.Backend {
	GinkgoHelper()
	schemas := recordstore.NewSchemas()
	declared, err := Schemas()
	Expect(err).NotTo(HaveOccurred())
	for _, schema := range declared {
		Expect(schemas.Register(schema.Kind, schema.Columns, schema.Options)).To(Succeed())
	}
	backend, err := sqlite.Open(sqlite.Options{Path: filepath.Join(dir, "records.sqlite"), Schema: schemas.Kind, SweepInterval: time.Hour})
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(backend.Close)
	return backend
}

func recorded(backend *sqlite.Backend, stream string) (rows []recordstore.Row, last int64) {
	GinkgoHelper()
	Expect(backend.Scan(context.Background(), stream, 0, func(seq int64, row recordstore.Row) error {
		rows, last = append(rows, row), seq
		return nil
	})).To(Succeed())
	return rows, last
}

var _ = Describe("a process's peaks", func() {
	It("are stored at most every half minute while it runs, and exactly when it exits or the capture ends", func() {
		backend := openRecords(GinkgoT().TempDir())
		store, err := NewStore(StoreOptions{Backend: backend, Stream: "capture"})
		Expect(err).NotTo(HaveOccurred())
		at := time.Unix(1000, 0).UTC()
		p, q := Identity{Key: "1@1", PID: 1, FirstObservedAt: at}, Identity{Key: "2@1", PID: 2, FirstObservedAt: at}
		apply := func(second int, rss uint64, cpu float64, o Observation) {
			GinkgoHelper()
			o.At, o.Tick = at.Add(time.Duration(second)*time.Second), store.tick+1
			for key := range map[string]bool{p.Key: true, q.Key: true} {
				o.Metrics = append(o.Metrics, metrics.Sample{Entity: key, Values: map[string]any{"rssBytes": rss, "cpuPercent": cpu}})
			}
			Expect(store.Apply(context.Background(), o)).To(Succeed())
		}
		apply(0, 100, 10, Observation{Processes: []Identity{p, q}})
		for second := 1; second < 30; second++ {
			apply(second, uint64(100+second), float64(10+second), Observation{})
		}
		_, last := recorded(backend, "capture")
		Expect(last).To(BeEquivalentTo(2), "no row is written while a peak is recent")
		apply(30, 50, 5, Observation{})
		rows, last := recorded(backend, "capture")
		Expect(last).To(BeEquivalentTo(4))
		Expect(rows).To(HaveEach(And(HaveKeyWithValue("peakRssBytes", BeNumerically("==", 129)), HaveKeyWithValue("peakCpuPercent", BeNumerically("==", 39)))))

		exited := at.Add(31 * time.Second)
		apply(31, 131, 39, Observation{Processes: []Identity{{Key: p.Key, PID: 1, FirstObservedAt: at, ExitedAt: &exited}}, Facets: []FacetObservation{{Process: p.Key, Exited: true}}})
		Expect(store.identities).To(HaveLen(1), "an exited process is not kept in memory")
		o := Observation{At: at.Add(32 * time.Second), Tick: store.tick + 1, Final: true, Metrics: []metrics.Sample{{Entity: q.Key, Values: map[string]any{"rssBytes": uint64(132)}}}}
		Expect(store.Apply(context.Background(), o)).To(Succeed())
		rows, _ = recorded(backend, "capture")
		Expect(rows).To(ConsistOf(
			And(HaveKeyWithValue("key", p.Key), HaveKeyWithValue("exitedAt", Not(BeNil())), HaveKeyWithValue("peakRssBytes", BeNumerically("==", 131))),
			And(HaveKeyWithValue("key", q.Key), HaveKeyWithValue("peakRssBytes", BeNumerically("==", 132))),
		))
	})
})

var _ = Describe("a host's mask", func() {
	It("reaches every text of a process, so none of them is stored or hashed as it was", func() {
		dir := GinkgoT().TempDir()
		backend := openRecords(dir)
		mask := func(value string) string { return strings.ReplaceAll(value, "hunter2", "****") }
		store, err := NewStore(StoreOptions{Backend: backend, Stream: "capture", Mask: mask})
		Expect(err).NotTo(HaveOccurred())
		at := time.Unix(1000, 0).UTC()
		group := GroupInfo{Key: "other:hunter2", Name: "hunter2", Target: "hunter2", Command: "hunter2 run", Context: groups.Context{CWD: "/hunter2", Repo: "/hunter2"}, Origin: groups.Origin{Service: "hunter2"}}
		o := Observation{At: at, Tick: 1,
			Processes: []Identity{{Key: "1@1", PID: 1, FirstObservedAt: at, Name: "hunter2", Command: "login hunter2", CWD: "/work/hunter2", Tags: map[string]string{"cwd": "/hunter2", "groupCommand": "hunter2"}, Groups: []GroupInfo{group}}},
			Facets:    []FacetObservation{{Process: "1@1", Complete: true, Descriptors: []clickyprocess.Descriptor{{FD: "1", Type: "REG", Name: "/work/hunter2.log"}}}},
			Metrics:   []metrics.Sample{{Entity: "1@1", Values: map[string]any{"rssBytes": uint64(1)}}},
		}
		Expect(store.Apply(context.Background(), o)).To(Succeed())
		rows, _ := recorded(backend, "capture")
		Expect(rows).To(HaveExactElements(And(HaveKeyWithValue("command", "login ****"), HaveKeyWithValue("cwd", "/work/****"))))
		facets, _ := recorded(backend, "capture-facets")
		Expect(facets).To(HaveLen(1))
		plain := NewFacetState()
		events, _ := plain.Diff(FacetObservation{Process: "1@1", Complete: true, Descriptors: []clickyprocess.Descriptor{{FD: "1", Type: "REG", Name: "/work/****.log"}}})
		Expect(facets[0]).To(HaveKeyWithValue("entity", events[0].Entity))
		Expect(backend.Close()).To(Succeed())
		files, err := filepath.Glob(filepath.Join(dir, "*", "*"))
		Expect(err).NotTo(HaveOccurred())
		Expect(files).NotTo(BeEmpty())
		for _, file := range files {
			content, err := os.ReadFile(file)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(content)).NotTo(ContainSubstring("hunter2"), file)
		}
	})
	It("runs before a long command is cut, which its row says", func() {
		backend := openRecords(GinkgoT().TempDir())
		store, err := NewStore(StoreOptions{Backend: backend, Stream: "capture", Mask: func(value string) string { return strings.ReplaceAll(value, "hunter2", "****") }})
		Expect(err).NotTo(HaveOccurred())
		at := time.Unix(1000, 0).UTC()
		command := strings.Repeat("-", maxValueBytes-4) + "hunter2 and more"
		Expect(store.Apply(context.Background(), Observation{At: at, Tick: 1, Processes: []Identity{{Key: "1@1", PID: 1, FirstObservedAt: at, Command: command}}})).To(Succeed())
		rows, _ := recorded(backend, "capture")
		Expect(rows).To(HaveLen(1))
		stored := rows[0]["command"].(string)
		Expect(stored).To(And(HavePrefix(strings.Repeat("-", maxValueBytes-4)+"****"), Not(ContainSubstring("and more"))))
		Expect(len(stored)).To(BeNumerically("<", maxValueBytes+64))
		Expect(rows[0]["truncated"]).To(ConsistOf("command"))
	})
	It("drops the end of a command that was cut as it was read, where half a secret may stand", func() {
		cache := newMaskCache(func(value string) string { return strings.ReplaceAll(value, "hunter2", "****") })
		command := strings.Repeat("hunter2 ", process.MaxCommandBytes/8-1) + " and hun"
		Expect(command).To(HaveLen(process.MaxCommandBytes))
		masked := cache.command(command)
		Expect(masked).To(And(HavePrefix("**** ****"), HaveSuffix("…"), Not(ContainSubstring("hun"))))
	})
	It("reads the name and the groups of a process off what is masked, also when a host gives none", func() {
		catalog, err := groups.LoadCatalog()
		Expect(err).NotTo(HaveOccurred())
		pids := func() (map[int]bool, error) { return map[int]bool{os.Getpid(): true}, nil }
		run := &capture{params: Params{}}
		run.store, err = NewStore(StoreOptions{Backend: openRecords(GinkgoT().TempDir()), Stream: "capture"})
		Expect(err).NotTo(HaveOccurred())
		options, err := collector{options: KindOptions{PIDs: pids}}.topOptions(Params{}, run.store)
		Expect(err).NotTo(HaveOccurred())
		listing := []process.Observed{{Process: clickyprocess.Process{PID: 1 << 22, Command: "npm publish --token hunter2"}}, {Process: clickyprocess.Process{PID: 1<<22 + 1, Command: "https://me:hunter2@example.com/tool x"}}}
		for _, group := range groups.Classify(listing, groups.ClassifyOptions{Catalog: catalog, Mask: options.Mask}) {
			Expect(group.Key + group.Rule.Name + group.Target).NotTo(ContainSubstring("hunter2"))
		}
		for _, identity := range run.identify(context.Background(), groups.Snapshot{}, map[int]string{}, listing) {
			Expect(identity.Name).NotTo(ContainSubstring("hunter2"))
		}
	})
	It("leaves the group's command masked in the tags too when a host gives none", func() {
		masked := newMaskCache(nil).identity(Identity{Command: "mysql --password hunter2", Tags: map[string]string{"groupCommand": "mysql --password hunter2"}})
		Expect(masked.Command).NotTo(ContainSubstring("hunter2"))
		Expect(masked.Tags["groupCommand"]).To(Equal(masked.Command))
	})
})

var _ = Describe("a cgroup's processes", func() {
	It("must exist at first, and have ended once the group is gone", func() {
		answers := []error{os.ErrNotExist, nil, os.ErrNotExist, os.ErrPermission}
		read := pidsUntilGone(func() (map[int]bool, error) {
			err := answers[0]
			answers = answers[1:]
			if err != nil {
				return nil, err
			}
			return map[int]bool{7: true}, nil
		})
		_, err := read()
		Expect(err).To(MatchError(os.ErrNotExist))
		Expect(read()).To(HaveKey(7))
		Expect(read()).To(BeEmpty())
		_, err = read()
		Expect(err).To(MatchError(os.ErrPermission))
	})
	It("are read at whole intervals of the clock, whenever the capture started", func() {
		at := time.Unix(1000, 0)
		Expect(untilTick(at.Add(400*time.Millisecond), time.Second)).To(Equal(600 * time.Millisecond))
		Expect(untilTick(at, time.Second)).To(Equal(time.Second))
	})
})
