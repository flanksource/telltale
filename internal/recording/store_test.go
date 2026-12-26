package recording

import (
	"context"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/tracing/processcapture"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/pflag"
)

const day = 24 * time.Hour

func TestRecording(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "Recording") }

var _ = Describe("managed recording", func() {
	It("rejects process IDs outside the positive int32 range before sampling", func() {
		pids := []int{0, -1}
		if strconv.IntSize > 32 {
			overflow := int64(math.MaxInt32) + 1
			pids = append(pids, int(overflow))
		}
		for _, pid := range pids {
			_, err := sample(context.Background(), pid, time.Now())
			Expect(err).To(MatchError(ContainSubstring("invalid process ID")))
		}
	})
	It("retains file, listening socket and peer transitions independently", func() {
		s, err := openStore(GinkgoT().TempDir(), 1<<20, day)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(s.root.Close)
		r, err := s.start(meta{ID: "ab", Started: time.Now()})
		Expect(err).NotTo(HaveOccurred())
		o := observer{state: processcapture.NewFacetState(), store: s, run: r}
		obs := processcapture.FacetObservation{At: time.Now(), Process: "100:1", Complete: true, Descriptors: []process.Descriptor{
			{Type: "REG", Name: "/example", FD: "1"},
			{Type: "IPv4", Protocol: "TCP", State: "LISTEN", LocalAddr: "127.0.0.1:8888", Port: 8888},
			{Type: "IPv4", Protocol: "TCP", State: "ESTABLISHED", RemoteAddr: "127.0.0.1:9999"},
		}}
		Expect(o.diff(obs)).To(Succeed())
		Expect(o.diff(obs)).To(Succeed())
		obs.Exited = true
		Expect(o.diff(obs)).To(Succeed())
		for _, kind := range []string{"files", "sockets", "connections"} {
			b, err := s.readPage(r.ID, kind, 0)
			Expect(err).NotTo(HaveOccurred())
			var page struct{ Rows []processcapture.FacetEvent }
			Expect(json.Unmarshal(b, &page)).To(Succeed())
			Expect(page.Rows).To(HaveLen(2))
			Expect(page.Rows[0].Operation).To(Equal("added"))
			Expect(page.Rows[1].Operation).To(Equal("removed"))
		}
	})
	It("evicts completed runs oldest first and removes expired recordings", func() {
		s, err := openStore(GinkgoT().TempDir(), 3*reserve, day)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(s.root.Close)
		for _, id := range []string{"aa", "bb", "cc", "dd"} {
			r, err := s.start(meta{ID: id, Started: time.Now()})
			Expect(err).NotTo(HaveOccurred())
			if id != "aa" {
				Expect(s.finish(r, "success", "")).To(Succeed())
			}
		}
		Expect(s.runs).To(HaveKey("aa"))
		Expect(s.runs).NotTo(HaveKey("bb"))
		s.runs["cc"].Finished = time.Now().Add(-day)
		Expect(s.prune(0)).To(Succeed())
		Expect(s.runs).NotTo(HaveKey("cc"))
		Expect(s.used).To(Equal(int64(2 * reserve)))
	})
	It("pages a live stream without skipping the first row of the next page", func() {
		s, err := openStore(GinkgoT().TempDir(), 1<<20, day)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(s.root.Close)
		r, err := s.start(meta{ID: "aa", Started: time.Now()})
		Expect(err).NotTo(HaveOccurred())
		for i := 0; i < 501; i++ {
			Expect(s.record(r, "output", i)).To(Succeed())
		}
		path := "/recordings?id=" + r.ID + "&kind=output"
		response := httptest.NewRecorder()
		s.query(response, httptest.NewRequest(http.MethodGet, path, nil))
		Expect(response.Code).To(Equal(http.StatusOK))
		var page struct {
			Rows []int
			Next int64
			More bool
		}
		Expect(json.Unmarshal(response.Body.Bytes(), &page)).To(Succeed())
		Expect(page.More).To(BeTrue())
		Expect(page.Rows).To(HaveLen(500))
		response = httptest.NewRecorder()
		s.query(response, httptest.NewRequest(http.MethodGet, path+"&offset="+strconv.FormatInt(page.Next, 10), nil))
		Expect(response.Code).To(Equal(http.StatusOK))
		Expect(json.Unmarshal(response.Body.Bytes(), &page)).To(Succeed())
		Expect(page.Rows).To(Equal([]int{500}))
		Expect(page.More).To(BeFalse())
	})
	It("parses, defaults and validates the retention flags", func() {
		var options Options
		flags := pflag.NewFlagSet("recorder", pflag.ContinueOnError)
		options.BindLimits(flags)
		Expect(options.MaxAge).To(Equal(7 * day))
		Expect(options.MaxBytes).To(Equal(int64(20 << 30)))
		Expect(flags.Parse([]string{"--recording-max-age=36h", "--recording-max-size=10737418240"})).To(Succeed())
		Expect(options.MaxAge).To(Equal(36 * time.Hour))
		Expect(options.MaxBytes).To(Equal(int64(10 << 30)))
		Expect(flags.Parse([]string{"--recording-max-size=lots"})).NotTo(Succeed())
		options.Socket, options.MaxBytes = "/run/recorder.sock", 0
		Expect(options.validate()).To(MatchError(ContainSubstring("at least")))
	})
	It("replaces only the socket of a daemon that is gone", func() {
		dir, err := os.MkdirTemp("/tmp", "recorder-")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(os.RemoveAll, dir)
		path := filepath.Join(dir, "s")
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		Expect(err).NotTo(HaveOccurred())
		listener.SetUnlinkOnClose(false)
		Expect(removeStaleSocket(path)).To(MatchError(ContainSubstring("another recorder")))
		Expect(listener.Close()).To(Succeed())
		Expect(path).To(BeAnExistingFile())
		Expect(removeStaleSocket(path)).To(Succeed())
		Expect(path).NotTo(BeAnExistingFile())
		Expect(os.WriteFile(path, nil, 0600)).To(Succeed())
		Expect(removeStaleSocket(path)).To(MatchError(ContainSubstring("not a socket")))
	})
	It("reserves active space and recovers interrupted writes", func() {
		dir := GinkgoT().TempDir()
		s, err := openStore(dir, 16384, day)
		Expect(err).NotTo(HaveOccurred())
		r, err := s.start(meta{ID: "aa", Started: time.Now()})
		Expect(err).NotTo(HaveOccurred())
		Expect(s.append(r, "stdout", make([]byte, 16384))).To(HaveOccurred())
		Expect(s.root.Close()).To(Succeed())
		recovered, err := openStore(dir, 16384, day)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(recovered.root.Close)
		Expect(recovered.runs["aa"].Reason).To(ContainSubstring("interrupted"))
	})
})
