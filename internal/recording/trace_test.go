package recording

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/flanksource/commons-db/recordstore"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/process"
	"github.com/flanksource/telltale/pkg/tracing/processcapture"
	"github.com/flanksource/telltale/pkg/tracing/target"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const testGroup = "/sys/fs/cgroup/job.scope"

type recorder struct {
	*store
	dir, url string
}

func serveRecorder(dir string) recorder {
	GinkgoHelper()
	s, err := openStore(dir, limited(1<<30))
	Expect(err).NotTo(HaveOccurred())
	server := httptest.NewServer(s.routes("test"))
	DeferCleanup(func() {
		server.Close()
		for _, r := range s.runs {
			Expect(r.trace.remove()).To(Succeed())
		}
		Expect(s.root.Close()).To(Succeed())
	})
	return recorder{store: s, dir: dir, url: server.URL}
}

func (r recorder) get(path string) (int, string) {
	GinkgoHelper()
	response, err := http.Get(r.url + path)
	Expect(err).NotTo(HaveOccurred())
	body, err := io.ReadAll(response.Body)
	Expect(errors.Join(err, response.Body.Close())).To(Succeed())
	return response.StatusCode, string(body)
}

// post starts a recording and returns what sends its frames and what ends it.
func (r recorder) post(header map[string]any) (send func(string), finish func()) {
	GinkgoHelper()
	reader, writer := io.Pipe()
	DeferCleanup(writer.Close) // a failed spec must not leave the server waiting
	done := make(chan int, 1)
	go func() {
		response, err := http.Post(r.url+"/recordings", "application/x-ndjson", reader)
		if err != nil {
			done <- 0
			return
		}
		_ = response.Body.Close()
		done <- response.StatusCode
	}()
	send = func(frame string) {
		GinkgoHelper()
		_, err := io.WriteString(writer, frame+"\n")
		Expect(err).NotTo(HaveOccurred())
	}
	encoded, err := json.Marshal(header)
	Expect(err).NotTo(HaveOccurred())
	send(string(encoded))
	return send, func() {
		GinkgoHelper()
		send(`{"kind":"finish","result":"success"}`)
		Expect(writer.Close()).To(Succeed())
		Eventually(done, 10*time.Second).Should(Receive(Equal(http.StatusNoContent)))
	}
}

type described struct {
	Live    bool      `json:"live"`
	Process traceRefs `json:"process"`
}

func (r recorder) describe(id string) described {
	GinkgoHelper()
	status, body := r.get("/recordings/" + id + "/trace")
	Expect(status).To(Equal(http.StatusOK), body)
	var answer described
	Expect(json.Unmarshal([]byte(body), &answer)).To(Succeed())
	return answer
}

func (r recorder) identities(id string, refs traceRefs) map[int]processcapture.Identity {
	GinkgoHelper()
	status, body := r.get(fmt.Sprintf("/recordings/%s/traces/api/v1/traces/%s/export?format=ndjson&stream=%s", id, refs.Tree.Kind, refs.Tree.Stream))
	Expect(status).To(Equal(http.StatusOK), body)
	found := map[int]processcapture.Identity{}
	for line := range strings.Lines(body) {
		var row processcapture.Identity
		Expect(json.Unmarshal([]byte(line), &row)).To(Succeed())
		found[row.PID] = row
	}
	return found
}

// samples expects all three streams to answer, and returns the highest memory
// sampled of each process.
func (r recorder) samples(id string, refs traceRefs) map[string]uint64 {
	GinkgoHelper()
	highest := map[string]uint64{}
	for _, ref := range []tracing.TraceRef{refs.Tree, refs.Samples, refs.Facets} {
		mount := fmt.Sprintf("/recordings/%s/traces/api/v1/traces/%s", id, ref.Kind)
		status, body := r.get(mount + "/seq?stream=" + ref.Stream)
		Expect(status).To(Equal(http.StatusOK), body)
		var last struct{ Seq int64 }
		Expect(json.Unmarshal([]byte(body), &last)).To(Succeed())
		Expect(last.Seq).To(BeNumerically(">", 0))
		status, body = r.get(fmt.Sprintf("%s/export?format=ndjson&stream=%s&afterSeq=0&toSeq=%d", mount, ref.Stream, last.Seq))
		Expect(status).To(Equal(http.StatusOK), body)
		Expect(body).NotTo(BeEmpty())
		if ref.Kind != processcapture.MetricsTable {
			continue
		}
		for line := range strings.Lines(body) {
			var row processcapture.MetricRow
			Expect(json.Unmarshal([]byte(line), &row)).To(Succeed())
			highest[row.Entity] = max(highest[row.Entity], row.RSSBytes)
		}
	}
	return highest
}

func startProcess(args ...string) *exec.Cmd {
	GinkgoHelper()
	command := exec.Command(args[0], args[1:]...)
	Expect(command.Start()).To(Succeed())
	DeferCleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	return command
}

func (r recorder) recordsOf(pids ...int) {
	r.members = func(target.Cgroup) func() (map[int]bool, error) {
		return func() (map[int]bool, error) {
			picked := map[int]bool{}
			for _, pid := range pids {
				picked[pid] = true
			}
			return picked, nil
		}
	}
}

func (r recorder) stored() string {
	GinkgoHelper()
	var content strings.Builder
	Expect(filepath.WalkDir(r.dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		read, err := os.ReadFile(path)
		content.Write(read)
		return err
	})).To(Succeed())
	return content.String()
}

var _ = Describe("the process trace of a recording", func() {
	It("is read while the job runs, after it, and after a restart, without the job's secrets", func() {
		r := serveRecorder(filepath.Join(GinkgoT().TempDir(), "recordings"))
		secret := "correct-horse  bättery"
		first, second := startProcess("sh", "-c", "sleep 6201; : "+secret), startProcess("sleep", "6202")
		r.recordsOf(first.Process.Pid, second.Process.Pid)
		send, finish := r.post(map[string]any{"id": "ab", "started": time.Now(), "group": testGroup, "pid": first.Process.Pid, "mask": []string{secret, ""}, "trace": "forged"})
		send(`{"kind":"stdout","text":"hello"}`)
		Eventually(func() int { status, _ := r.get("/recordings/ab/trace"); return status }, 10*time.Second).Should(Equal(http.StatusOK))
		trace := r.describe("ab")
		Expect(trace.Live).To(BeTrue())
		Expect(trace.Process.Samples.Kind).To(Equal("process_metrics"))
		Expect(r.samples("ab", trace.Process)).To(HaveLen(2), "read while it is written")
		found := r.identities("ab", trace.Process)
		Expect(found).To(And(HaveLen(2), HaveKey(first.Process.Pid), HaveKey(second.Process.Pid)))
		Expect(found[first.Process.Pid].Command).To(Equal("sh -c sleep 6201; : ****"))

		Expect(second.Process.Kill()).To(Succeed())
		_ = second.Wait()
		Eventually(func() *time.Time { return r.identities("ab", trace.Process)[second.Process.Pid].ExitedAt }, 10*time.Second).Should(HaveValue(BeTemporally("~", time.Now(), 5*time.Second)))
		finish()

		_, listing := r.get("/recordings")
		var rows []meta
		Expect(json.Unmarshal([]byte(listing), &rows)).To(Succeed())
		Expect(rows).To(HaveExactElements(And(HaveField("Reason", ""), HaveField("Result", "success"), HaveField("Trace", trace.Process.Tree.Stream), HaveField("Size", BeNumerically(">", reserve+16<<10)))))
		stored := r.stored()
		for _, leaked := range []string{"correct-horse", "bättery"} {
			Expect(stored).NotTo(ContainSubstring(leaked))
			Expect(listing).NotTo(ContainSubstring(leaked))
		}
		_, output := r.get("/recordings?id=ab&kind=output")
		Expect(output).To(ContainSubstring("hello"))

		restarted := serveRecorder(r.dir)
		for _, reader := range []recorder{r, restarted} {
			ended := reader.describe("ab")
			Expect(ended).To(Equal(described{Process: trace.Process}))
			highest := reader.samples("ab", ended.Process)
			for _, identity := range reader.identities("ab", ended.Process) {
				Expect(identity.PeakRSSBytes).To(Equal(highest[identity.Key]), "peaks are exact at the end, also of a process that still runs")
			}
		}
		Expect(restarted.sweep(time.Now().Add(2 * traceIdle))).To(Succeed())
		Expect(restarted.runs["ab"].trace.release).To(BeNil(), "a store that nobody reads is closed")
		Expect(restarted.describe("ab").Process).To(Equal(trace.Process))
	})
	It("may fail without losing the output, and the recording says why", func() {
		r := serveRecorder(GinkgoT().TempDir())
		r.members = func(target.Cgroup) func() (map[int]bool, error) {
			return func() (map[int]bool, error) {
				return nil, fmt.Errorf("%w: no cgroup of s3cret", target.ErrUnsupportedSeam)
			}
		}
		send, finish := r.post(map[string]any{"id": "cd", "started": time.Now(), "group": testGroup, "pid": 1, "mask": []string{"s3cret"}})
		send(`{"kind":"stdout","text":"kept"}`)
		send(`{"kind":"metrics","metrics":{"cpu":1}}`)
		finish()
		Expect(r.runs["cd"].Reason).To(And(ContainSubstring("process capture failed"), ContainSubstring("no cgroup of ****")))
		Expect(r.runs["cd"].Result).To(Equal("success"))
		_, output := r.get("/recordings?id=cd&kind=output")
		Expect(output).To(ContainSubstring("kept"))
		status, body := r.get("/recordings/cd/trace")
		Expect(status).To(Equal(http.StatusNotFound))
		Expect(body).To(MatchJSON(`{"code":"process_capture_unavailable","error":"` + r.runs["cd"].Reason + `"}`))
		Expect(serveRecorder(r.dir).runs["cd"].Untraced).To(Equal(r.runs["cd"].Reason), "told after a restart too")
	})
	DescribeTable("is not recorded of a job whose secrets are not known or can't be masked, while its output is", func(mask any, reason string) {
		r := serveRecorder(GinkgoT().TempDir())
		sleeper := startProcess("sleep", "6205")
		r.recordsOf(sleeper.Process.Pid)
		header := map[string]any{"id": "a2", "started": time.Now(), "group": testGroup, "pid": 1, "untraced": "forged"}
		if mask != false {
			header["mask"] = mask
		}
		send, finish := r.post(header)
		send(`{"kind":"stdout","text":"kept"}`)
		Eventually(func() int { status, _ := r.get("/recordings?id=a2&kind=output"); return status }, 10*time.Second).Should(Equal(http.StatusOK))
		status, body := r.get("/recordings/a2/trace")
		Expect(status).To(Equal(http.StatusNotFound))
		var refused traceError
		Expect(json.Unmarshal([]byte(body), &refused)).To(Succeed())
		Expect(refused.Code).To(Equal("process_capture_unavailable"))
		Expect(refused.Error).To(And(HavePrefix("processes are not recorded: "), ContainSubstring(reason), Not(ContainSubstring("ddd"))))
		finish()
		Expect(r.runs["a2"].meta).To(And(HaveField("Reason", refused.Error), HaveField("Result", "success"), HaveField("Trace", "")))
		_, output := r.get("/recordings?id=a2&kind=output")
		Expect(output).To(ContainSubstring("kept"))
		Expect(filepath.Join(r.dir, "a2", traceDir)).NotTo(BeAnExistingFile())
	},
		Entry("no list", false, "did not name the secrets"),
		Entry("null", nil, "did not name the secrets"),
		Entry("a secret that is too long", []string{strings.Repeat(strings.Repeat("\x7f", 250)+"d", 1700)}, "longer than 8192 bytes"),
		Entry("too many secrets", make([]string, maxSecrets+1), "more than 1000"),
	)
	It("ends at its limit, which leaves what others recorded", func() {
		r := serveRecorder(GinkgoT().TempDir())
		sleeper := startProcess("sleep", "6206")
		r.recordsOf(sleeper.Process.Pid)
		r.maxTrace = 1
		send, finish := r.post(map[string]any{"id": "a3", "started": time.Now(), "group": testGroup, "pid": 1, "mask": []string{}})
		Eventually(func() bool { return r.describe("a3").Live }, 10*time.Second).Should(BeFalse())
		send(`{"kind":"stdout","text":"after"}`)
		finish()
		Expect(r.runs["a3"].Reason).To(Equal("process capture ended: the process records reached the most that one recording may take"))
		Expect(r.identities("a3", r.describe("a3").Process)).To(HaveKey(sleeper.Process.Pid))
		_, output := r.get("/recordings?id=a3&kind=output")
		Expect(output).To(ContainSubstring("after"))
	})
	It("goes on after failed readings, which the recording tells without what they said", func() {
		r := serveRecorder(GinkgoT().TempDir())
		sleeper := startProcess("sleep", "6204")
		var calls atomic.Int32
		r.members = func(target.Cgroup) func() (map[int]bool, error) {
			return func() (map[int]bool, error) {
				switch call := calls.Add(1); {
				case call == 1 || call == 3:
					return nil, errors.New("cannot read s3cret")
				case call > 5:
					return nil, os.ErrNotExist // the group was removed
				}
				return map[int]bool{sleeper.Process.Pid: true}, nil
			}
		}
		_, finish := r.post(map[string]any{"id": "a1", "started": time.Now(), "group": testGroup, "pid": 1, "mask": []string{}})
		Eventually(calls.Load, 20*time.Second).Should(BeNumerically(">", 6))
		Expect(r.describe("a1").Live).To(BeTrue(), "the removed group ends nothing")
		finish()
		Expect(r.runs["a1"].Reason).To(Equal("process readings failed for 2 s: the processes could not be read"))
		Expect(r.runs["a1"].Result).To(Equal("success"))
		Expect(r.identities("a1", r.describe("a1").Process)).To(HaveKey(sleeper.Process.Pid))
	})
	It("is missing from a recording of an older recorder, which still loads, lists and expires", func() {
		dir := GinkgoT().TempDir()
		Expect(os.Mkdir(filepath.Join(dir, "ef"), 0o700)).To(Succeed())
		old, err := json.Marshal(meta{ID: "ef", Started: time.Now(), Finished: time.Now(), Result: "success"})
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "ef", "meta"), old, 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(dir, "ef", "processes"), make([]byte, 100), 0o600)).To(Succeed())
		r := serveRecorder(dir)
		Expect(r.runs["ef"].Size).To(BeEquivalentTo(reserve + 100))
		status, body := r.get("/recordings/ef/trace")
		Expect(status).To(Equal(http.StatusNotFound))
		Expect(body).To(ContainSubstring(`"no_process_trace"`))
		status, _ = r.get("/recordings?id=ef&kind=processes")
		Expect(status).To(Equal(http.StatusBadRequest))
		r.runs["ef"].Finished = time.Now().Add(-day)
		Expect(r.sweep(time.Now())).To(Succeed())
		Expect(filepath.Join(dir, "ef")).NotTo(BeAnExistingFile())
	})
	It("counts towards the limit, which removes finished recordings, open or not, and never one being written", func() {
		r := serveRecorder(GinkgoT().TempDir())
		sleeper := startProcess("sleep", "6203")
		r.recordsOf(sleeper.Process.Pid)
		_, finish := r.post(map[string]any{"id": "aa", "started": time.Now(), "group": testGroup, "pid": 1, "mask": []string{}})
		Eventually(func() int { status, _ := r.get("/recordings/aa/trace"); return status }, 10*time.Second).Should(Equal(http.StatusOK))
		finish()
		refs := r.describe("aa").Process
		Expect(r.identities("aa", refs)).To(HaveKey(sleeper.Process.Pid))
		_, finish = r.post(map[string]any{"id": "bb", "started": time.Now(), "group": testGroup, "pid": 1, "mask": []string{}})
		Eventually(func() int { status, _ := r.get("/recordings/bb/trace"); return status }, 10*time.Second).Should(Equal(http.StatusOK))
		r.Lock()
		r.limit = reserve + 1
		r.Unlock()
		Eventually(func() string { r.Lock(); defer r.Unlock(); return r.runs["bb"].Reason }, 10*time.Second).Should(ContainSubstring("recording capacity reached"))
		Expect(filepath.Join(r.dir, "aa")).NotTo(BeAnExistingFile())
		status, body := r.get("/recordings/aa/trace")
		Expect(status).To(Equal(http.StatusNotFound))
		Expect(body).To(ContainSubstring(`"recording_not_found"`))
		Expect(r.describe("bb").Live).To(BeFalse())
		r.Lock()
		r.limit = 1 << 30
		r.Unlock()
		finish()
		Expect(r.runs["bb"].Size).To(Equal(r.used))
	})
})

var _ = Describe("the trace routes", func() {
	It("only read, and only what traceserve reads records with", func() {
		for path, want := range map[string]bool{
			"api/v1/traces/kinds": true, "api/v1/traces/process/seq": true, "api/v1/traces/process_metrics/export": true, "api/v1/traces/process_facets/seq": true,
			"": false, "api/v1/traces/process/sessions": false, "api/v1/traces/kinds/seq": false, "api/v1/traces/http/seq": false, "api/v1/traces/process/seq/x": false,
			"api/v1/sessions": false, "api/v1/sessions/x/checkpoint": false, "api/v1/profile/x/sessions": false,
		} {
			Expect(readable(path)).To(Equal(want), path)
		}
		r := serveRecorder(GinkgoT().TempDir())
		for _, path := range []string{"/trace", "/traces/api/v1/sessions/x/checkpoint", "/traces/api/v1/traces/process/sessions"} {
			response, err := http.Post(r.url+"/recordings/ab"+path, "application/json", strings.NewReader("{}"))
			Expect(err).NotTo(HaveOccurred())
			Expect(response.Body.Close()).To(Succeed())
			Expect(response.StatusCode).To(Equal(http.StatusMethodNotAllowed), path)
		}
	})
	It("refuse a window larger than one answer, naming the part that fits", func() {
		r := serveRecorder(GinkgoT().TempDir())
		recorded, err := r.start(meta{ID: "ab", Started: time.Now()})
		Expect(err).NotTo(HaveOccurred())
		recorded.Trace = "x"
		close(recorded.trace.ready)
		kinds, err := traceKinds(process.NewSampler(), processcapture.KindOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded.trace.open(kinds)).To(Succeed())
		var rows []recordstore.Row
		for pid := 1; pid <= 10; pid++ {
			row, err := recordstore.EncodeRow(processcapture.Identity{Key: strconv.Itoa(pid), PID: pid, Command: strings.Repeat("x", 1<<20)})
			Expect(err).NotTo(HaveOccurred())
			rows = append(rows, row)
		}
		_, err = recorded.trace.runtime.Results.Backend.Append(context.Background(), "x", processcapture.Kind, rows)
		Expect(err).NotTo(HaveOccurred())
		export := func(window string) (int, string) {
			return r.get("/recordings/ab/traces/api/v1/traces/process/export?format=ndjson&stream=x" + window)
		}
		status, body := export("&afterSeq=1")
		Expect(status).To(Equal(http.StatusRequestEntityTooLarge))
		var refused traceError
		Expect(json.Unmarshal([]byte(body), &refused)).To(Succeed())
		Expect(refused).To(And(HaveField("Code", "window_too_large"), HaveField("ToSeq", BeEquivalentTo(8))))
		status, body = export("&afterSeq=1&toSeq=8")
		Expect(status).To(Equal(http.StatusOK))
		Expect(strings.Count(body, "\n")).To(Equal(7))
		status, body = export("&afterSeq=8")
		Expect(status).To(Equal(http.StatusOK))
		Expect(strings.Count(body, "\n")).To(Equal(2))
	})
})

func maskOf(values ...string) func(string) string {
	GinkgoHelper()
	mask, err := newMask(values)
	Expect(err).NotTo(HaveOccurred())
	return mask
}

var _ = Describe("a job's secrets", func() {
	It("are masked in the forms they may have, with what looks like one", func() {
		mask := maskOf("s3cret/va+lue  of the job", "ab\n")
		Expect(mask("login s3cret/va+lue of the job s3cret%2Fva%2Blue++of+the+job")).To(Equal("login **** ****"))
		Expect(mask("npm publish --npm-token hunter2 -u me:hunter2 ./dist")).To(Equal("npm publish --npm-token **** -u me:**** ./dist"))
	})
	It("are bounded together", func() {
		_, err := newMask(slices.Repeat([]string{strings.Repeat("d", 8000)}, 100))
		Expect(err).To(MatchError(And(ContainSubstring("longer than 262144 bytes together"), Not(ContainSubstring("dd")))))
	})
	It("of any other job stay out of the reason when the host cannot be listed", func() {
		err := errors.New(`list processes: ps: ps row "1 0 login hunter2"`)
		Expect(captureReason(err, maskOf())).To(Equal("process capture failed: the host's processes could not be listed"))
	})
})
