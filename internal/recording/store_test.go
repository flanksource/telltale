package recording

import (
	"encoding/json"
	"github.com/flanksource/clicky/process"
	"github.com/flanksource/telltale/pkg/tracing/processcapture"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"path/filepath"
	"testing"
	"time"
)

func TestRecording(t *testing.T) { RegisterFailHandler(Fail); RunSpecs(t, "Recording") }

var _ = Describe("managed recording", func() {
	It("retains file, listening socket and peer transitions independently", func() {
		s, err := openStore(GinkgoT().TempDir(), 1<<20)
		Expect(err).NotTo(HaveOccurred())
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
			b, err := readPage(filepath.Join(s.dir, r.ID, kind), 0)
			Expect(err).NotTo(HaveOccurred())
			var page struct{ Rows []processcapture.FacetEvent }
			Expect(json.Unmarshal(b, &page)).To(Succeed())
			Expect(page.Rows).To(HaveLen(2))
			Expect(page.Rows[0].Operation).To(Equal("added"))
			Expect(page.Rows[1].Operation).To(Equal("removed"))
		}
	})
	It("evicts completed runs oldest first and removes expired recordings", func() {
		s, err := openStore(GinkgoT().TempDir(), 3*reserve)
		Expect(err).NotTo(HaveOccurred())
		for _, id := range []string{"aa", "bb", "cc", "dd"} {
			r, err := s.start(meta{ID: id, Started: time.Now()})
			Expect(err).NotTo(HaveOccurred())
			if id != "aa" {
				Expect(s.finish(r, "success", "")).To(Succeed())
			}
		}
		Expect(s.runs).To(HaveKey("aa"))
		Expect(s.runs).NotTo(HaveKey("bb"))
		s.runs["cc"].Finished = time.Now().Add(-retention)
		Expect(s.prune(0)).To(Succeed())
		Expect(s.runs).NotTo(HaveKey("cc"))
		Expect(s.used).To(Equal(int64(2 * reserve)))
	})
	It("pages a live stream without skipping the first row of the next page", func() {
		s, err := openStore(GinkgoT().TempDir(), 1<<20)
		Expect(err).NotTo(HaveOccurred())
		r, err := s.start(meta{ID: "aa", Started: time.Now()})
		Expect(err).NotTo(HaveOccurred())
		for i := 0; i < 501; i++ {
			Expect(s.record(r, "output", i)).To(Succeed())
		}
		path := filepath.Join(s.dir, r.ID, "output")
		b, err := readPage(path, 0)
		Expect(err).NotTo(HaveOccurred())
		var page struct {
			Rows []int
			Next int64
			More bool
		}
		Expect(json.Unmarshal(b, &page)).To(Succeed())
		Expect(page.More).To(BeTrue())
		Expect(page.Rows).To(HaveLen(500))
		b, err = readPage(path, page.Next)
		Expect(err).NotTo(HaveOccurred())
		Expect(json.Unmarshal(b, &page)).To(Succeed())
		Expect(page.Rows).To(Equal([]int{500}))
		Expect(page.More).To(BeFalse())
	})
	It("reserves active space and recovers interrupted writes", func() {
		dir := GinkgoT().TempDir()
		s, err := openStore(dir, 16384)
		Expect(err).NotTo(HaveOccurred())
		r, err := s.start(meta{ID: "aa", Started: time.Now()})
		Expect(err).NotTo(HaveOccurred())
		Expect(s.append(r, "stdout", make([]byte, 16384))).To(HaveOccurred())
		recovered, err := openStore(dir, 16384)
		Expect(err).NotTo(HaveOccurred())
		Expect(recovered.runs["aa"].Reason).To(ContainSubstring("interrupted"))
	})
})
