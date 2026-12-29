package vault_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// served are the ledgers of books behind real servers.
type served struct {
	*books
	keepers map[string]*vault.Keeper
	logs    map[string]*ledger.Log
	// away is a ledger that does not answer.
	away    atomic.Value
	servers map[string]*httptest.Server
	ahead   time.Duration
}

func (s *served) clock() time.Time { return time.Now().Add(s.ahead) }

func serve(ctx context.Context, organizations ...string) *served {
	GinkgoHelper()
	s := &served{books: newBooks(organizations...), servers: map[string]*httptest.Server{}, keepers: map[string]*vault.Keeper{}, logs: map[string]*ledger.Log{}}
	seeds, handlers := map[string][]byte{}, map[string]*ledger.Handler{}
	for i, name := range organizations {
		seeds[name], handlers[name] = ledger.NewSeed(), &ledger.Handler{}
		s.servers[name] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.away.Load() == name {
				http.Error(w, "away", http.StatusBadGateway)
				return
			}
			handlers[name].ServeHTTP(w, r)
		}))
		DeferCleanup(s.servers[name].Close)
		genesis := vault.Genesis{Organization: name, Need: 2}
		for _, admin := range admins(name) {
			genesis.Admins = append(genesis.Admins, vault.Admin{Name: filepath.Base(admin), Key: must(vault.Point(s.signers[admin].Key.Public()))})
		}
		o := must(client.Begin{Environment: ledger.Test, Genesis: genesis, Seed: seeds[name], URL: s.servers[name].URL, Now: s.now}.Make())
		s.network.Organizations[i] = *o
	}
	for i, name := range organizations {
		o := s.network.Organizations[i]
		log := must(ledger.OpenLog(ledger.Options{Environment: ledger.Test, Organization: name, Directory: GinkgoT().TempDir(), Seed: seeds[name], Refresh: time.Millisecond, Now: s.clock,
			Witnesses: func(entries []ledger.Entry) map[string]ledger.Asked { return s.keepers[name].Witnesses(entries) }}))
		keeper := must(vault.NewKeeper(vault.KeeperOptions{Network: s.network, Log: log, Organization: name, Seed: seeds[name], Directory: GinkgoT().TempDir(), Now: s.clock}))
		s.keepers[name], s.logs[name] = keeper, log
		must(log.Append(ctx, o.First))
		*handlers[name] = ledger.Handler{Log: log, Admit: keeper.Admit, Reader: keeper.Reader}
	}
	return s
}

func (s *served) node(id string, member *vault.Signed) *vault.Node {
	GinkgoHelper()
	return must(vault.NewNode(vault.NodeOptions{Network: s.network, Signer: s.signers[id], Member: member, Directory: GinkgoT().TempDir(), Now: s.clock}))
}

// join enrols somebody through the ledger's own server.
func (s *served) join(ctx context.Context, m vault.Member) *vault.Signed {
	GinkgoHelper()
	admin := s.node(m.Organization+"/admin-1", nil)
	d := must(client.Enrol(admin, m))
	Expect(d.Signed.Sign(s.signers[m.Organization+"/admin-2"])).To(Succeed())
	Expect(d.Record(ctx, admin)).To(Succeed())
	return &d.Signed
}

var _ = Describe("who may read a ledger", func() {
	ctx := context.Background()
	var s *served
	BeforeEach(func() { s = serve(ctx, "acme", "partner") })

	// reads asks one ledger alone.
	reads := func(node *vault.Node, organization string) error {
		_, err := node.Reads(organization).Entries(ctx, 0)
		return err
	}

	It("is a member of any organization, from the moment that it is enrolled", func() {
		carol := s.node("partner/admin-1", nil)
		Expect(reads(carol, "acme")).To(Succeed())
		m := s.member("partner/carol-iphone", "carol")
		node := s.node("partner/carol-iphone", s.join(ctx, m))
		Expect(reads(node, "partner")).To(Succeed())
		Expect(reads(node, "acme")).To(Succeed(), "though acme's ledger looked at the partner's just before")
	})

	It("is nobody who was suspended, there or in another organization", func() {
		m := s.member("partner/carol-iphone", "carol")
		node := s.node("partner/carol-iphone", s.join(ctx, m))
		Expect(reads(node, "acme")).To(Succeed())
		Expect(client.Suspend(ctx, s.node("partner/admin-1", nil), "partner/carol-iphone", "lost")).To(Succeed())
		Expect(reads(node, "partner")).To(MatchError(ContainSubstring("partner/carol-iphone is suspended: lost")))
		s.ahead += 10 * time.Second
		Expect(reads(node, "acme")).To(MatchError(ContainSubstring("partner/carol-iphone is suspended: lost")))
	})

	It("is nobody with a key that was replaced, or an enrolment that was never recorded", func() {
		m := s.member("acme/alice-iphone", "alice")
		old := s.node("acme/alice-iphone", s.join(ctx, m))
		s.now = s.clock()
		s.join(ctx, s.member("acme/alice-iphone", "alice"))
		Expect(reads(old, "acme")).To(MatchError(ContainSubstring("nothing shows that this is acme/alice-iphone")))

		draft := must(client.Enrol(s.node("acme/admin-1", nil), s.member("acme/mallory-iphone", "mallory")))
		Expect(draft.Signed.Sign(s.signers["acme/admin-2"])).To(Succeed())
		Expect(reads(s.node("acme/mallory-iphone", &draft.Signed), "acme")).To(MatchError(ContainSubstring("nobody knows acme/mallory-iphone")))
	})

	It("is nobody of an organization whose ledger cannot say who is suspended", func() {
		node := s.node("partner/carol-iphone", s.join(ctx, s.member("partner/carol-iphone", "carol")))
		alice := s.node("acme/alice-iphone", s.join(ctx, s.member("acme/alice-iphone", "alice")))
		Expect(reads(node, "acme")).To(Succeed())
		s.servers["partner"].Close()
		s.ahead += 6 * time.Minute
		Expect(reads(node, "acme")).To(MatchError(ContainSubstring("nobody knows who is suspended")))
		Expect(reads(alice, "acme")).To(Succeed(), "its own members need no other ledger")
	})

	It("is somebody at once when a ledger that was never read answers", func() {
		admin := s.node("partner/admin-1", nil)
		d := must(client.Enrol(admin, s.member("partner/carol-iphone", "carol")))
		Expect(d.Signed.Sign(s.signers["partner/admin-2"])).To(Succeed())
		Expect(admin.Record(ctx, &d.Signed)).To(Succeed(), "which asks nothing of acme's ledger")
		carol := s.node("partner/carol-iphone", &d.Signed)
		s.away.Store("partner")
		Expect(s.keepers["acme"].Follow(ctx)).NotTo(Succeed())
		Expect(reads(carol, "acme")).To(MatchError(ContainSubstring("the ledger of partner cannot be read")))
		s.away.Store("")
		Expect(reads(carol, "acme")).To(Succeed())
	})

	It("takes an enrolment that was replaced for no other", func() {
		first := s.join(ctx, s.member("acme/alice-iphone", "alice"))
		s.now = s.clock()
		never := s.say("acme", s.clock(), vault.KindMember, s.member("acme/alice-iphone", "alice"), admins("acme")...)
		s.now = s.clock()
		time.Sleep(2 * time.Millisecond)
		s.join(ctx, s.member("acme/alice-iphone", "alice"))
		admin := s.node("acme/admin-1", nil)
		Expect(admin.Record(ctx, first)).To(Succeed(), "it changes nothing")
		Expect(admin.Record(ctx, never)).To(MatchError(ContainSubstring("was enrolled or suspended after this was signed")))
	})

	It("takes nothing for other readers than it was signed for, and has every organization read who is suspended", func() {
		s.join(ctx, s.member("acme/bob-iphone", "bob"))
		suspend := func(readers ...string) *vault.Signed {
			signed := must(vault.NewSigned(vault.KindSuspend, ledger.Origin(ledger.Test, "acme"), s.clock(), readers, vault.Suspend{Member: "acme/bob-iphone", Reason: "lost"}))
			Expect(signed.Sign(s.signers["acme/admin-1"])).To(Succeed())
			return signed
		}
		entry := ledger.NewEntry([]string{"acme"}, must(json.Marshal(suspend("partner"))))
		Expect(s.keepers["acme"].Admit(ctx, entry)).To(MatchError(ContainSubstring("recorded for acme to read, and was signed for acme, partner")))
		Expect(s.node("acme/admin-1", nil).Record(ctx, suspend())).To(MatchError(ContainSubstring("this is not for partner")))
	})

	It("tells who recorded something when the ledger keeps it from others", func() {
		admin := s.node("acme/admin-1", nil)
		s.join(ctx, s.member("acme/bob-iphone", "bob"))
		// Whoever runs the ledger narrows what they were given.
		honest := s.servers["acme"].Config.Handler
		s.servers["acme"].Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				honest.ServeHTTP(w, r)
				return
			}
			var e ledger.Entry
			if err := json.NewDecoder(r.Body).Decode(&e); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			e.Audience = []string{"acme"}
			index, err := s.logs["acme"].Append(r.Context(), e)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]int64{"index": index})
		})
		Expect(client.Suspend(ctx, admin, "acme/bob-iphone", "lost")).To(MatchError(ContainSubstring("has the entry for acme, and not for acme, partner")))
	})

	It("does not take the word of a ledger for another's", func() {
		text, err := json.Marshal(map[string]any{"by": ledger.Origin(ledger.Test, "partner"), "at": time.Now().Unix(), "signature": must(ledger.SignAs(ledger.Origin(ledger.Test, "partner"), ledger.NewSeed(), []byte("text\n")))})
		Expect(err).NotTo(HaveOccurred())
		r := must(http.NewRequest(http.MethodGet, s.servers["acme"].URL+"/v1/ledger/entries?from=0", nil))
		r.Header.Set("Telltale-Vault-Reader", base64.StdEncoding.EncodeToString(text))
		response := must(http.DefaultClient.Do(r))
		defer func() { _ = response.Body.Close() }()
		Expect(response.StatusCode).To(Equal(http.StatusUnauthorized))
	})
})
