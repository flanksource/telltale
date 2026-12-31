package processcapture

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	clickyprocess "github.com/flanksource/clicky/process"
	"github.com/flanksource/commons-db/recordstore/sqlite"
	"github.com/flanksource/telltale/pkg/tracing/groups"
	"github.com/flanksource/telltale/pkg/tracing/process"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("a process that changes its command", func() {
	const secret = "hunter2"
	var (
		run     *capture
		backend *sqlite.Backend
		dir     string
	)
	started, at := time.Unix(900, 0).UTC(), time.Unix(1000, 0).UTC()
	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		backend = openRecords(dir)
		store, err := NewStore(StoreOptions{Backend: backend, Stream: "capture", Mask: func(value string) string { return strings.ReplaceAll(value, secret, "****") }})
		Expect(err).NotTo(HaveOccurred())
		run = &capture{store: store}
	})
	// tick lists one process, or none for an empty command.
	tick := func(second int, final bool, p clickyprocess.Process) {
		GinkgoHelper()
		snapshot := groups.Snapshot{Frame: groups.Frame{SampledAt: at.Add(time.Duration(second) * time.Second)}, Alive: func(string) bool { return p.Command != "" }}
		if p.Command != "" {
			p.PID, p.StartedAt = 1<<22, &started
			key := process.Key(p)
			snapshot.Observed = []process.Observed{{Process: p}}
			snapshot.Processes = []groups.ProcessSample{{Key: key, GroupKey: "g"}}
			snapshot.Frame.Groups = []groups.GroupSample{{Key: "g", Name: strings.Fields(p.Command)[0], Command: p.Command}}
		}
		Expect(run.record(context.Background(), snapshot, final)).To(Succeed())
	}
	runs := func(second int, command string) {
		GinkgoHelper()
		tick(second, false, clickyprocess.Process{Command: command})
	}
	// stored is the one row, and how many were written for it.
	stored := func() (map[string]any, int64) {
		GinkgoHelper()
		rows, last := recorded(backend, "capture")
		Expect(rows).To(HaveLen(1))
		return rows[0], last
	}

	It("is stored as what it runs after its exec, with its first times and its peaks", func() {
		tick(0, false, clickyprocess.Process{Command: "sh -c (setsid sleep 5 &)", RSSBytes: 900})
		tick(1, false, clickyprocess.Process{Command: "/usr/bin/sleep 5", RSSBytes: 100})
		row, last := stored()
		Expect(row).To(And(HaveKeyWithValue("command", "/usr/bin/sleep 5"), HaveKeyWithValue("name", "sleep"), HaveKeyWithValue("peakRssBytes", BeNumerically("==", 900))))
		Expect(fmt.Sprint(row["groups"], row["tags"])).To(And(ContainSubstring("/usr/bin/sleep"), Not(ContainSubstring("setsid"))))
		Expect(row["firstObservedAt"]).To(ContainSubstring(at.Format("2006-01-02T15:04:05")))
		Expect(row["startedAt"]).To(ContainSubstring(started.Format("2006-01-02T15:04:05")))
		Expect(last).To(BeEquivalentTo(2))
		runs(2, "/usr/bin/sleep 5")
		_, last = stored()
		Expect(last).To(BeEquivalentTo(2), "the same command writes nothing")
	})
	It("stores its title at once three times, then every half minute, and the latest at its exit", func() {
		for second := range 40 {
			runs(second, fmt.Sprintf("postgres: query %d", second))
		}
		row, last := stored()
		Expect(last).To(BeEquivalentTo(1 + commandChanges + 1))
		Expect(row["command"]).To(Equal("postgres: query 33"))
		runs(40, "")
		row, last = stored()
		Expect(last).To(BeEquivalentTo(6))
		Expect(row).To(And(HaveKeyWithValue("command", "postgres: query 39"), HaveKeyWithValue("exitedAt", Not(BeNil()))))
		Expect(run.store.commands).To(BeEmpty())
	})
	It("stores its latest title at the capture's end, and none that went back", func() {
		for second := range 4 {
			runs(second, fmt.Sprintf("nginx: %d", second))
		}
		runs(4, "nginx: busy")
		runs(5, "nginx: 3")
		tick(6, true, clickyprocess.Process{Command: "nginx: 3"})
		_, last := stored()
		Expect(last).To(BeEquivalentTo(4))
		tick(7, true, clickyprocess.Process{Command: "nginx: done"})
		row, last := stored()
		Expect(row["command"]).To(Equal("nginx: done"))
		Expect(last).To(BeEquivalentTo(5))
	})
	It("keeps its command when ps prints a name for want of one", func() {
		runs(0, "worker --all")
		runs(1, "[worker]")
		runs(2, "(worker)")
		runs(3, "[worker] <defunct>")
		tick(4, true, clickyprocess.Process{Command: "worker", Status: "zombie"})
		row, last := stored()
		Expect(row["command"]).To(Equal("worker --all"))
		Expect(last).To(BeEquivalentTo(1))
	})
	It("is compared as listed, and neither stored nor kept with its secrets", func() {
		runs(0, "login "+secret)
		runs(1, "login "+secret)
		_, last := stored()
		Expect(last).To(BeEquivalentTo(1), "a masked command is no change")
		for second, command := range []string{"a", "b", "c"} {
			runs(2+second, command)
		}
		runs(5, "again "+secret)
		Expect(run.store.commands).To(HaveLen(1))
		for _, held := range run.store.commands {
			Expect(held.pending.Command).To(Equal("again ****"))
			Expect(fmt.Sprintf("%+v", *held.pending)).NotTo(ContainSubstring(secret))
		}
		runs(6, "")
		Expect(backend.Close()).To(Succeed())
		files, err := filepath.Glob(filepath.Join(dir, "*", "*"))
		Expect(err).NotTo(HaveOccurred())
		Expect(files).NotTo(BeEmpty())
		for _, file := range files {
			content, err := os.ReadFile(file)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(content)).NotTo(ContainSubstring(secret), file)
		}
	})
	It("is no change beyond what a row holds of it", func() {
		long := "ld " + strings.Repeat("o", maxValueBytes)
		runs(0, long+"1")
		runs(1, long+"1")
		runs(2, long+"2")
		row, last := stored()
		Expect(last).To(BeEquivalentTo(1))
		Expect(row["truncated"]).To(ContainElement("command"))
	})
})
