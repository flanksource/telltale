package ledger_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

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
		witnesses []*httptest.Server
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

	BeforeEach(func() {
		now, seed, reader, witnesses = time.Unix(1_800_000_000, 0), ledger.NewSeed(), "acme", nil
		options = ledger.Options{Environment: ledger.Test, Organization: "acme", Directory: GinkgoT().TempDir(), Seed: seed, Need: 2, Witnesses: map[string]ledger.Submit{}, Now: clock}
		// The key of a log depends only on its seed and origin.
		probe, err := ledger.OpenLog(ledger.Options{Environment: ledger.Test, Organization: "acme", Directory: GinkgoT().TempDir(), Seed: seed, Need: 1, Keys: []string{witnessKey(clock)}})
		Expect(err).NotTo(HaveOccurred())
		for i := range 2 {
			cosigner, err := ledger.NewCosigner(fmt.Sprintf("witness-%d", i), ledger.NewSeed(), clock)
			Expect(err).NotTo(HaveOccurred())
			w, err := ledger.NewWitness(cosigner, []string{probe.Key()}, filepath.Join(GinkgoT().TempDir(), "witness.jsonl"))
			Expect(err).NotTo(HaveOccurred())
			s := httptest.NewServer(w)
			DeferCleanup(s.Close)
			witnesses = append(witnesses, s)
			options.Keys = append(options.Keys, cosigner.VerifierKey())
			options.Witnesses[cosigner.Name()] = ledger.SubmitTo(nil, s.URL)
		}
		log, err = ledger.OpenLog(options)
		Expect(err).NotTo(HaveOccurred())
		server = serve(log)
		genesis := ledger.NewEntry([]string{"acme", "partner"}, []byte("genesis"))
		_, err = log.Append(ctx, genesis)
		Expect(err).NotTo(HaveOccurred())
		trust = ledger.Trust{Origin: ledger.Origin(ledger.Test, "acme"), Key: log.Key(), Witnesses: options.Keys, Need: 2, Genesis: genesis.Digest}
	})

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
		// Witnesses that forgot are the worst case.
		old.Need, old.Witnesses, old.Keys = 1, map[string]ledger.Submit{}, nil
		forged, err := ledger.NewCosigner("forgetful", ledger.NewSeed(), clock)
		Expect(err).NotTo(HaveOccurred())
		w, err := ledger.NewWitness(forged, []string{log.Key()}, filepath.Join(GinkgoT().TempDir(), "w"))
		Expect(err).NotTo(HaveOccurred())
		s := httptest.NewServer(w)
		DeferCleanup(s.Close)
		old.Keys, old.Witnesses["forgetful"] = []string{forged.VerifierKey()}, ledger.SubmitTo(nil, s.URL)
		shorter, err := ledger.OpenLog(old)
		Expect(err).NotTo(HaveOccurred())
		add(shorter, "another beginning", "acme")
		server = serve(shorter)
		trust.Witnesses, trust.Need = old.Keys, 1
		Expect(replica(directory).Sync(ctx)).To(MatchError(ContainSubstring("went back from 2 entries to 1")))
		add(shorter, "two", "acme")
		add(shorter, "three", "acme")
		Expect(replica(directory).Sync(ctx)).To(MatchError(ContainSubstring("shows another version")))
	})

	It("cannot show two versions, because witnesses refuse the second", func() {
		add(log, "one", "acme")
		split := options
		split.Directory = GinkgoT().TempDir()
		other, err := ledger.OpenLog(split)
		Expect(err).NotTo(HaveOccurred())
		for _, text := range []string{"a", "b", "c"} {
			_, err = other.Append(ctx, ledger.NewEntry([]string{"acme"}, []byte(text)))
			Expect(err).To(MatchError(ledger.ErrUnwitnessed))
		}
	})

	It("does not count an entry until enough witnesses cosign", func() {
		witnesses[1].Close()
		_, err := log.Append(ctx, ledger.NewEntry([]string{"acme"}, []byte("unseen")))
		Expect(err).To(MatchError(ledger.ErrUnwitnessed))
		mine := replica(GinkgoT().TempDir())
		Expect(mine.Sync(ctx)).NotTo(Succeed())
		Expect(contents(mine)).To(BeEmpty())
	})

	It("says when an entry was there, and when there was nothing more", func() {
		index := add(log, "a request", "acme")
		asked := now
		now = now.Add(20 * time.Minute)
		add(log, "later", "acme")
		now = now.Add(time.Minute)
		mine := replica(GinkgoT().TempDir())
		Expect(mine.Sync(ctx)).To(Succeed())
		Expect(mine.Recorded(ctx, index)).To(BeTemporally("==", asked))
		_, fresh := mine.Entries()
		Expect(fresh).To(BeTemporally("==", now))
	})

	It("needs more than half of its witnesses, each with a key of its own", func() {
		trust.Need = 1
		_, err := ledger.OpenReplica(trust, nil, "acme", GinkgoT().TempDir())
		Expect(err).To(MatchError(ContainSubstring("it needs at least 2")))
		key := ledger.NewSeed()
		trust.Need, trust.Witnesses = 2, nil
		for _, name := range []string{"one", "two"} {
			same, err := ledger.NewCosigner(name, key, clock)
			Expect(err).NotTo(HaveOccurred())
			trust.Witnesses = append(trust.Witnesses, same.VerifierKey())
		}
		_, err = ledger.OpenReplica(trust, nil, "acme", GinkgoT().TempDir())
		Expect(err).To(MatchError(ContainSubstring("witness two is there twice")))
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

func witnessKey(clock func() time.Time) string {
	GinkgoHelper()
	cosigner, err := ledger.NewCosigner("probe", ledger.NewSeed(), clock)
	Expect(err).NotTo(HaveOccurred())
	return cosigner.VerifierKey()
}
