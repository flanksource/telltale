package ledger_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/mod/sumdb/tlog"

	"github.com/flanksource/telltale/pkg/vault/ledger"
)

func TestLedger(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault ledger")
}

var _ = Describe("a ledger", func() {
	ctx := context.Background()
	var (
		now       time.Time
		seed      []byte
		options   ledger.Options
		witnesses map[string]*httptest.Server
		asked     map[string]ledger.Asked
		quorum    ledger.Quorum
		log       *ledger.Log
		server    *httptest.Server
		reader    string
		trust     ledger.Trust
	)
	clock := func() time.Time { return now }
	serve := func(l *ledger.Log) *httptest.Server {
		s := httptest.NewServer(ledger.Handler{Log: l, Admit: func(context.Context, ledger.Entry) error { return nil },
			Reader: func(*http.Request) (string, error) { return reader, nil }})
		DeferCleanup(s.Close)
		return s
	}
	add := func(l *ledger.Log, text string, audience ...string) int64 {
		GinkgoHelper()
		index, err := l.Append(ctx, ledger.NewEntry(audience, []byte(text)))
		Expect(err).NotTo(HaveOccurred())
		return index
	}
	replica := func(directory string) *ledger.Replica {
		GinkgoHelper()
		r, err := ledger.OpenReplica(trust, &ledger.Client{URL: server.URL}, reader, directory)
		Expect(err).NotTo(HaveOccurred())
		return r
	}
	contents := func(r *ledger.Replica) (texts []string) {
		entries, _ := r.Entries()
		for _, e := range entries {
			texts = append(texts, string(e.Content))
		}
		return texts
	}

	It("does not grow while people only read it, and still says that it is of now", func() {
		add(log, "one", "acme")
		entries, content := log.Size()
		size := func() int64 {
			GinkgoHelper()
			info, err := os.Stat(filepath.Join(options.Directory, "checkpoints.jsonl"))
			Expect(err).NotTo(HaveOccurred())
			return info.Size()
		}
		before := size()
		r := replica(GinkgoT().TempDir())
		for range 50 {
			now = now.Add(time.Minute)
			Expect(r.Sync(ctx)).To(Succeed())
			_, latest := r.Entries()
			Expect(latest.At).To(BeTemporally("~", now, time.Second))
		}
		Expect(size()).To(Equal(before))
		now = now.Add(time.Hour)
		Expect(r.Sync(ctx)).To(Succeed())
		Expect(size()).To(BeNumerically(">", before), "once an hour")

		now = now.Add(time.Minute)
		Expect(r.Sync(ctx)).To(Succeed())
		now = now.Add(-3 * time.Second)
		again, err := ledger.OpenLog(options)
		Expect(err).NotTo(HaveOccurred())
		server.Close()
		server = serve(again)
		r = replica(GinkgoT().TempDir())
		Expect(r.Sync(ctx)).To(Succeed())
		_, latest := r.Entries()
		Expect(latest.At).To(BeTemporally(">", now), "it knows after a restart with an earlier clock what it said last")
		add(again, "two", "acme")
		Expect(r.Sync(ctx)).To(Succeed())
		more, larger := again.Size()
		Expect([]int64{int64(more), larger}).To(Equal([]int64{int64(entries) + 1, content + 3}))
	})

	BeforeEach(func() {
		now, seed, reader, witnesses, asked, quorum = time.Unix(1_800_000_000, 0), ledger.NewSeed(), "acme", map[string]*httptest.Server{}, map[string]ledger.Asked{}, ledger.Quorum{Need: 2}
		options = ledger.Options{Environment: ledger.Test, Organization: "acme", Directory: GinkgoT().TempDir(), Seed: seed, Now: clock, Witnesses: func([]ledger.Entry) map[string]ledger.Asked { return asked }}
		var err error
		log, err = ledger.OpenLog(options)
		Expect(err).NotTo(HaveOccurred())
		for _, name := range []string{"acme/cloud", "partner/cloud"} {
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			Expect(err).NotTo(HaveOccurred())
			point, err := key.PublicKey.Bytes()
			Expect(err).NotTo(HaveOccurred())
			cosigner, err := ledger.NewCosigner(name, key, clock)
			Expect(err).NotTo(HaveOccurred())
			w, err := ledger.NewWitness(cosigner, []string{log.Key()}, filepath.Join(GinkgoT().TempDir(), "witnessed.jsonl"))
			Expect(err).NotTo(HaveOccurred())
			witnesses[name] = httptest.NewServer(w)
			DeferCleanup(witnesses[name].Close)
			quorum.Keys = append(quorum.Keys, ledger.WitnessKey{Name: name, Point: point})
		}
		server = serve(log)
		genesis := ledger.NewEntry([]string{"acme", "partner"}, []byte("genesis"))
		_, err = log.Append(ctx, genesis)
		Expect(err).NotTo(HaveOccurred())
		trust = ledger.Trust{Origin: ledger.Origin(ledger.Test, "acme"), Key: log.Key(), Genesis: genesis.Digest}
	})

	// witnessed has the ledger ask both.
	witnessed := func() {
		for name, s := range witnesses {
			for _, key := range quorum.Keys {
				if key.Name == name {
					asked[name] = ledger.Asked{Point: key.Point, Submit: ledger.SubmitTo(nil, s.URL)}
				}
			}
		}
	}
	current := func(r *ledger.Replica) error {
		GinkgoHelper()
		Expect(r.Sync(ctx)).To(Succeed())
		_, latest := r.Entries()
		return quorum.Current(trust.Origin, latest.Signed, now, time.Minute)
	}

	It("copies every entry, and shows contents only to their audience", func() {
		add(log, "for both", "acme", "partner")
		add(log, "for acme", "acme")
		mine := replica(GinkgoT().TempDir())
		Expect(mine.Sync(ctx)).To(Succeed())
		Expect(contents(mine)).To(Equal([]string{"genesis", "for both", "for acme"}))

		reader = "partner"
		theirs := replica(GinkgoT().TempDir())
		Expect(theirs.Sync(ctx)).To(Succeed())
		Expect(contents(theirs)).To(Equal([]string{"genesis", "for both", ""}))
		mineHead, err := mine.Head()
		Expect(err).NotTo(HaveOccurred())
		Expect(theirs.Head()).To(Equal(mineHead))
	})

	It("cannot withhold an entry from its audience without saying so", func() {
		add(log, "a canary was used", "acme")
		mine := replica(GinkgoT().TempDir())
		reader = "partner"
		Expect(mine.Sync(ctx)).To(MatchError(ContainSubstring("withholds entry 1, which is for acme")))
		Expect(contents(mine)).To(BeEmpty())
	})

	It("is refused when it goes back, also after a restart of the copy", func() {
		directory := GinkgoT().TempDir()
		add(log, "one", "acme")
		mine := replica(directory)
		Expect(mine.Sync(ctx)).To(Succeed())

		old := options
		old.Directory = GinkgoT().TempDir()
		shorter, err := ledger.OpenLog(old)
		Expect(err).NotTo(HaveOccurred())
		add(shorter, "another beginning", "acme")
		server = serve(shorter)
		Expect(replica(directory).Sync(ctx)).To(MatchError(ContainSubstring("went back from 2 entries to 1")))
		add(shorter, "two", "acme")
		add(shorter, "three", "acme")
		Expect(replica(directory).Sync(ctx)).To(MatchError(ContainSubstring("shows another version")))
	})

	It("needs no witness, and can then show two versions unseen", func() {
		index := add(log, "one", "acme")
		mine := replica(GinkgoT().TempDir())
		Expect(mine.Sync(ctx)).To(Succeed())
		Expect(contents(mine)).To(Equal([]string{"genesis", "one"}))
		Expect(current(mine)).To(MatchError(ledger.ErrUnwitnessed))
		_, err := mine.Witnessed(ctx, index, quorum)
		Expect(err).To(MatchError(ContainSubstring("too few witnesses")))
	})

	It("cannot show a second version to who relies on witnesses", func() {
		witnessed()
		add(log, "one", "acme")
		Expect(current(replica(GinkgoT().TempDir()))).To(Succeed())
		split := options
		split.Directory = GinkgoT().TempDir()
		other, err := ledger.OpenLog(split)
		Expect(err).NotTo(HaveOccurred())
		genesis, err := log.Entries(ctx, "acme", 0)
		Expect(err).NotTo(HaveOccurred())
		_, err = other.Append(ctx, genesis[0])
		Expect(err).NotTo(HaveOccurred())
		server = serve(other)
		for _, text := range []string{"a", "b", "c"} {
			add(other, text, "acme")
			now = now.Add(time.Minute)
			Expect(current(replica(GinkgoT().TempDir()))).To(MatchError(ledger.ErrUnwitnessed))
		}
	})

	It("counts for who relies on witnesses only once enough of them saw it", func() {
		witnessed()
		address := witnesses["partner/cloud"].Listener.Addr().String()
		witnesses["partner/cloud"].Close()
		index := add(log, "unseen", "acme")
		mine := replica(GinkgoT().TempDir())
		Expect(current(mine)).To(MatchError(ContainSubstring("has 1 of 2")))

		handler := witnesses["partner/cloud"].Config.Handler
		listener, err := net.Listen("tcp", address)
		Expect(err).NotTo(HaveOccurred())
		again := &httptest.Server{Listener: listener, Config: &http.Server{Handler: handler}} //nolint:gosec // a test on this computer
		again.Start()
		DeferCleanup(again.Close)
		now = now.Add(time.Minute)
		Expect(current(mine)).To(Succeed())
		Expect(mine.Witnessed(ctx, index, quorum)).To(BeTemporally("==", now))
		Expect(mine.Recorded(index)).To(BeTemporally("==", now.Add(-time.Minute)), "that is only what the ledger says")
	})

	It("goes on when a witness answers nonsense", func() {
		witnessed()
		honest := asked["acme/cloud"]
		mine := replica(GinkgoT().TempDir())
		for _, line := range []string{"nonsense\n", "\u2014 acme/cloud AAAAAAAAAAAAAAAAAAAAAAAA\n"} {
			asked["acme/cloud"] = ledger.Asked{Point: honest.Point, Submit: func(context.Context, int64, tlog.TreeProof, []byte) ([]byte, error) { return []byte(line), nil }}
			index := add(log, line, "acme")
			Expect(current(mine)).To(MatchError(ContainSubstring("has 1 of 2")))
			asked["acme/cloud"] = honest
			now = now.Add(time.Minute)
			Expect(current(mine)).To(Succeed())
			Expect(mine.Witnessed(ctx, index, quorum)).To(BeTemporally("==", now), "it is not stuck")
			now = now.Add(time.Minute)
		}
	})

	It("does not take the time of one witness that lies, as long as enough others signed", func() {
		for name, off := range map[string]time.Duration{"partner/ahead": 1000 * time.Hour, "partner/behind": -1000 * time.Hour} {
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			Expect(err).NotTo(HaveOccurred())
			point, err := key.PublicKey.Bytes()
			Expect(err).NotTo(HaveOccurred())
			cosigner, err := ledger.NewCosigner(name, key, func() time.Time { return now.Add(off) })
			Expect(err).NotTo(HaveOccurred())
			w, err := ledger.NewWitness(cosigner, []string{log.Key()}, filepath.Join(GinkgoT().TempDir(), "witnessed.jsonl"))
			Expect(err).NotTo(HaveOccurred())
			s := httptest.NewServer(w)
			DeferCleanup(s.Close)
			witnessed()
			asked[name] = ledger.Asked{Point: point, Submit: ledger.SubmitTo(nil, s.URL)}
			index := add(log, name, "acme")
			mine := replica(GinkgoT().TempDir())
			Expect(mine.Sync(ctx)).To(Succeed())
			with := quorum
			with.Keys = append(slices.Clone(quorum.Keys), ledger.WitnessKey{Name: name, Point: point})
			Expect(mine.Witnessed(ctx, index, with)).To(BeTemporally("==", now), name)
			delete(asked, name)
		}
	})

	It("does not count a key twice, or an old signature", func() {
		witnessed()
		add(log, "one", "acme")
		mine := replica(GinkgoT().TempDir())
		Expect(current(mine)).To(Succeed())
		_, latest := mine.Entries()
		at := func(q ledger.Quorum, later time.Duration) error {
			return q.Current(trust.Origin, latest.Signed, now.Add(later), time.Minute)
		}
		Expect(at(quorum, time.Hour)).To(MatchError(ledger.ErrUnwitnessed))
		twice := quorum
		twice.Keys = []ledger.WitnessKey{quorum.Keys[1], quorum.Keys[1]}
		Expect(at(twice, 0)).To(MatchError(ContainSubstring("has 1 of 2")))
		other := quorum
		other.Keys = []ledger.WitnessKey{{Name: "acme/cloud", Point: quorum.Keys[1].Point}, quorum.Keys[1]}
		Expect(at(other, 0)).To(MatchError(ContainSubstring("has 1 of 2")), "the name goes with the key")
	})

	It("says when an entry was there, and when there was nothing more", func() {
		index := add(log, "a request", "acme")
		asked := now
		now = now.Add(20 * time.Minute)
		add(log, "later", "acme")
		now = now.Add(time.Minute)
		mine := replica(GinkgoT().TempDir())
		Expect(mine.Sync(ctx)).To(Succeed())
		Expect(mine.Recorded(index)).To(BeTemporally("==", asked))
		_, latest := mine.Entries()
		Expect(latest.At).To(BeTemporally("==", now))
		reader = "partner"
		theirs := replica(GinkgoT().TempDir())
		Expect(theirs.Sync(ctx)).To(Succeed())
		Expect(theirs.Recorded(index)).To(BeTemporally("==", asked), "it is the same for everybody, also who cannot read it")
	})

	It("cannot tell somebody another time for an entry", func() {
		add(log, "a policy", "acme")
		shown, honest := 0*time.Second, serve(log).Config.Handler
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/v1/ledger/entries" {
				honest.ServeHTTP(w, r)
				return
			}
			entries, err := log.Entries(ctx, "acme", 0)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			entries[1].At += int64(shown.Seconds())
			_ = json.NewEncoder(w).Encode(entries)
		}))
		DeferCleanup(server.Close)
		Expect(replica(GinkgoT().TempDir()).Sync(ctx)).To(Succeed())
		shown = time.Second
		Expect(replica(GinkgoT().TempDir()).Sync(ctx)).To(MatchError(ContainSubstring("shows another version")))
	})

	It("cannot date an entry before what somebody saw without it", func() {
		shown := serve(log).Config.Handler
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { shown.ServeHTTP(w, r) }))
		DeferCleanup(server.Close)
		mine := replica(GinkgoT().TempDir())
		now = now.Add(time.Hour)
		Expect(mine.Sync(ctx)).To(Succeed())
		// A ledger that starts again from the same entries forgets that it signed that.
		again := options
		again.Directory = GinkgoT().TempDir()
		back := now.Add(-30 * time.Minute)
		again.Now = func() time.Time { return back }
		data, err := os.ReadFile(filepath.Join(options.Directory, "entries.jsonl"))
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(again.Directory, "entries.jsonl"), data, 0o600)).To(Succeed())
		liar, err := ledger.OpenLog(again)
		Expect(err).NotTo(HaveOccurred())
		add(liar, "it was there all along", "acme")
		shown = serve(liar).Config.Handler
		Expect(mine.Sync(ctx)).To(MatchError(ContainSubstring("the entry is dated back")))
		Expect(contents(mine)).To(Equal([]string{"genesis"}))
	})

	It("goes on when its clock is set back", func() {
		mine := replica(GinkgoT().TempDir())
		add(log, "one", "acme")
		Expect(mine.Sync(ctx)).To(Succeed())
		before := now
		now = now.Add(-time.Minute)
		index := add(log, "two", "acme")
		Expect(mine.Sync(ctx)).To(Succeed())
		Expect(mine.Recorded(index)).To(BeTemporally("==", before))
	})

	It("does not say that it has an entry for more readers than it does", func() {
		entry := ledger.NewEntry([]string{"acme"}, []byte("one"))
		index, err := log.Append(ctx, entry)
		Expect(err).NotTo(HaveOccurred())
		mine := replica(GinkgoT().TempDir())
		Expect(mine.Holds(ctx, index, entry)).To(Succeed())
		entry.Audience = []string{"acme", "partner"}
		_, err = log.Append(ctx, entry)
		Expect(err).To(MatchError(ContainSubstring("the entry is there already, for acme")))
		Expect(mine.Holds(ctx, index, entry)).To(MatchError(ContainSubstring("has the entry for acme, and not for acme, partner")))
		Expect(mine.Holds(ctx, 0, entry)).To(MatchError(ContainSubstring("does not have the entry")))
	})

	It("can be followed by several processes with one copy", func() {
		directory := GinkgoT().TempDir()
		one, two := replica(directory), replica(directory)
		for i := range 3 {
			add(log, fmt.Sprint("entry ", i), "acme")
			Expect(one.Sync(ctx)).To(Succeed())
			Expect(two.Sync(ctx)).To(Succeed())
		}
		add(log, "last", "acme")
		failed := make(chan error, 2)
		for _, r := range []*ledger.Replica{one, two} {
			go func() { failed <- r.Sync(ctx) }()
		}
		Expect(<-failed).To(Succeed())
		Expect(<-failed).To(Succeed())
		want := []string{"genesis", "entry 0", "entry 1", "entry 2", "last"}
		Expect(contents(one)).To(Equal(want))
		Expect(contents(two)).To(Equal(want))
		Expect(contents(replica(directory))).To(Equal(want))
	})

	It("drops a last line that a process did not finish", func() {
		directory := GinkgoT().TempDir()
		add(log, "one", "acme")
		Expect(replica(directory).Sync(ctx)).To(Succeed())
		path := filepath.Join(directory, "ledger-acme.jsonl")
		whole, err := os.ReadFile(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(path, append(whole, `{"audience":["ac`...), 0o600)).To(Succeed())
		add(log, "two", "acme")
		again := replica(directory)
		Expect(again.Sync(ctx)).To(Succeed())
		Expect(contents(again)).To(Equal([]string{"genesis", "one", "two"}))
	})

	It("knows its own past heads", func() {
		mine := replica(GinkgoT().TempDir())
		Expect(mine.Sync(ctx)).To(Succeed())
		head, err := mine.Head()
		Expect(err).NotTo(HaveOccurred())
		add(log, "one", "acme")
		Expect(mine.Sync(ctx)).To(Succeed())
		Expect(mine.Has(head)).To(Succeed())
		head.Size = 2
		Expect(mine.Has(head)).NotTo(Succeed())
	})

	It("continues after a restart", func() {
		add(log, "one", "acme")
		again, err := ledger.OpenLog(options)
		Expect(err).NotTo(HaveOccurred())
		Expect(add(again, "two", "acme")).To(Equal(int64(2)))
	})

	It("keeps test and production apart, and refuses another ledger's genesis", func() {
		production := trust
		production.Origin = ledger.Origin(ledger.Production, "acme")
		_, err := ledger.OpenReplica(production, nil, "acme", GinkgoT().TempDir())
		Expect(err).To(MatchError(ContainSubstring("the key of ledger telltale-vault/production/acme is one of telltale-vault/test/acme")))
		trust.Genesis = "another"
		Expect(replica(GinkgoT().TempDir()).Sync(ctx)).To(MatchError(ContainSubstring("does not begin with the entry that is trusted")))
	})
})
