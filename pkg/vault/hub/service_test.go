package hub_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/notify"
	"github.com/flanksource/telltale/pkg/vault/hub/remote"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/federation"
)

// pushed is what an imitation of Apple's service got.
type pushed struct {
	mu   sync.Mutex
	got  []string
	fail error
}

func (p *pushed) Send(_ context.Context, address string, e notify.Event) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail != nil {
		return p.fail
	}
	p.got = append(p.got, string(e.Kind)+" "+address[:4])
	return nil
}

func (p *pushed) failing(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fail = err
}

func (p *pushed) all() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{}, p.got...)
}

var _ = Describe("a hub of several organizations", func() {
	var (
		f         *federation.Federation
		apple     *pushed
		server    *httptest.Server
		serving   http.Handler
		directory string
		stop      func()
		hooked    chan string
		hook      *httptest.Server
	)
	start := func(ctx context.Context) {
		GinkgoHelper()
		var admitted []string
		for _, o := range f.Organizations {
			admitted = append(admitted, o.Ledger.Genesis)
		}
		h := must(hub.New(ctx, hub.Options{Directory: directory, Key: keeper.NewLocal([32]byte{1}), Organizations: admitted[:2], Client: &http.Client{Timeout: 10 * time.Second}, Address: func(string) error { return nil }, Push: apple, Interval: 50 * time.Millisecond}))
		serving = h
		running, cancel := context.WithCancel(context.WithoutCancel(ctx))
		done := make(chan struct{})
		go func() { defer close(done); h.Run(running) }()
		stop = sync.OnceFunc(func() { cancel(); <-done; Expect(h.Close()).To(Succeed()) })
	}
	BeforeEach(func(ctx SpecContext) {
		f, apple, directory, hooked = federation.Start(ctx, "acme", "partner", "stranger"), &pushed{}, GinkgoT().TempDir(), make(chan string, 20)
		hook = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { hooked <- string(must(io.ReadAll(r.Body))) }))
		DeferCleanup(hook.Close)
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serving.ServeHTTP(w, r) }))
		DeferCleanup(server.Close)
		start(ctx)
		DeferCleanup(func() { stop() })
	})

	at := func(node *vault.Node) remote.Hub {
		return remote.Hub{URL: server.URL, HTTP: http.DefaultClient, Node: node}
	}
	admin := func(name string) *vault.Node { GinkgoHelper(); return f.Node(name, nil) }
	connect := func(ctx context.Context, organization string) {
		GinkgoHelper()
		member := must(at(admin(organization + "/admin-1")).Connect(ctx))
		Expect(member.ID()).To(Equal(organization + "/hub"))
		f.Enrol(ctx, *member)
	}
	// reaches has a device say where Apple finds it, once the hub has read that it is enrolled.
	reaches := func(ctx context.Context, node *vault.Node, token string) {
		GinkgoHelper()
		Eventually(func() error { return at(node).Address(ctx, strings.Repeat(token, 64/len(token))) }, "10s", "50ms").Should(Succeed())
	}

	It("lets in only those whom its operator chose, by one of their administrators", func(ctx SpecContext) {
		_, err := at(admin("stranger/admin-1")).Connect(ctx)
		Expect(err).To(MatchError(ContainSubstring("this hub is not for telltale-vault/test/stranger")))
		node, _ := f.Device(ctx, "acme/alice-iphone", "alice")
		_, err = at(node).Connect(ctx)
		Expect(err).To(MatchError(ContainSubstring("nobody knows acme/alice-iphone")))
		_, err = at(admin("acme/admin-1")).Fetch(ctx)
		Expect(err).To(MatchError(ContainSubstring("is not connected to this hub")))
		first := must(at(admin("acme/admin-1")).Connect(ctx))
		Expect(must(at(admin("acme/admin-2")).Connect(ctx))).To(Equal(first), "it is the same hub to both")
	})

	It("collects signatures for a member, and tells the device that it is enrolled", func(ctx SpecContext) {
		connect(ctx, "acme")
		member, _ := f.NewDevice("acme/alice-iphone", "alice")
		place := at(admin("acme/admin-1")).Place()
		ask := func() (int, error) {
			got, err := remote.Enrolment(ctx, http.DefaultClient, place, f.Network, &member)
			if err != nil || got.Signed == nil {
				return got.Has, err
			}
			return 100, nil
		}
		one, two := admin("acme/admin-1"), admin("acme/admin-2")
		d := must(client.Enrol(one, member))
		must(at(one).Share(ctx, &d.Signed))
		Expect(must(ask())).To(Equal(1))

		waiting := must(at(two).Fetch(ctx)).Drafts
		Expect(waiting).To(HaveLen(1))
		Expect(must(two.Sync(ctx)).Enough(&waiting[0])).To(MatchError(ContainSubstring("1 of the 2 administrators")))
		Expect(waiting[0].Sign(two.Signer)).To(Succeed())
		complete := must(at(two).Share(ctx, &waiting[0]))
		Expect(must(two.Sync(ctx)).Enough(complete)).To(Succeed())
		Expect(must(ask())).To(Equal(2), "it only counts once it is recorded")
		Expect((&client.Draft{Signed: *complete}).Record(ctx, two)).To(Succeed())
		Eventually(ask, "10s", "50ms").Should(Equal(100))
		Eventually(func() []vault.Signed { return must(at(two).Fetch(ctx)).Drafts }, "10s", "50ms").Should(BeEmpty(), "nobody has to sign it any more")
	})

	It("takes no signature that will not count, and no draft from who is no administrator", func(ctx SpecContext) {
		connect(ctx, "acme")
		connect(ctx, "partner")
		member, _ := f.NewDevice("acme/mallory-iphone", "mallory")
		one := admin("acme/admin-1")
		d := must(client.Enrol(one, member))
		forged := d.Signed
		forged.Signatures = append(forged.Signatures, vault.Signature{By: "acme/admin-2", Value: forged.Signatures[0].Value})
		_, err := at(one).Share(ctx, &forged)
		Expect(err).To(MatchError(ContainSubstring("the signature of acme/admin-2 is wrong")))
		_, err = at(admin("partner/admin-1")).Share(ctx, &d.Signed)
		Expect(err).To(MatchError(ContainSubstring("partner has nothing to say about that")))
		device, _ := f.Device(ctx, "acme/alice-iphone", "alice")
		Eventually(func() error { _, err := at(device).Share(ctx, &d.Signed); return err }, "10s", "50ms").Should(MatchError(ContainSubstring("acme/alice-iphone is not an administrator")))
	})

	It("shows an organization nothing of another one", func(ctx SpecContext) {
		connect(ctx, "acme")
		connect(ctx, "partner")
		member, _ := f.NewDevice("acme/alice-iphone", "alice")
		one := admin("acme/admin-1")
		must(at(one).Share(ctx, &must(client.Enrol(one, member)).Signed))
		Expect(must(at(admin("acme/admin-2")).Fetch(ctx)).Drafts).To(HaveLen(1))
		Expect(must(at(admin("partner/admin-1")).Fetch(ctx)).Drafts).To(BeEmpty())
		Expect(at(admin("partner/admin-1")).Watch(ctx, "acme/alice-iphone")).To(MatchError(ContainSubstring("is not a device of partner")))
	})

	It("hears nobody who was suspended, and nothing twice", func(ctx SpecContext) {
		connect(ctx, "acme")
		device, _ := f.Device(ctx, "acme/alice-iphone", "alice")
		reaches(ctx, device, "a1b2")
		Expect(client.Suspend(ctx, admin("acme/admin-1"), "acme/alice-iphone", "lost")).To(Succeed())
		Eventually(func() error { return at(device).Address(ctx, strings.Repeat("c3d4", 16)) }, "10s", "50ms").Should(MatchError(ContainSubstring("acme/alice-iphone is suspended: lost")))

		one := admin("acme/admin-1")
		signed := must(vault.NewSigned(vault.KindFetch, one.Origin(), one.Now(), nil, struct{}{}))
		Expect(signed.Sign(one.Signer)).To(Succeed())
		post := func(s *vault.Signed) int {
			response := must(http.Post(server.URL+"/v1/statements", "application/json", strings.NewReader(string(must(json.Marshal(s))))))
			defer func() { _ = response.Body.Close() }()
			return response.StatusCode
		}
		Expect(post(signed)).To(Equal(http.StatusOK))
		Expect(post(signed)).To(Equal(http.StatusConflict))
		old := must(vault.NewSigned(vault.KindFetch, one.Origin(), one.Now().Add(-time.Hour), nil, struct{}{}))
		Expect(old.Sign(one.Signer)).To(Succeed())
		Expect(post(old)).To(Equal(http.StatusForbidden))
	})

	It("changes the network once enough administrators signed, and never a ledger that is known", func(ctx SpecContext) {
		connect(ctx, "acme")
		one, two := admin("acme/admin-1"), admin("acme/admin-2")
		next := *f.Network
		next.Apps = append([]string{"TEAM.com.example.other"}, next.Apps...)
		d := must(client.ChangeNetwork(one, &next))
		must(at(one).Share(ctx, &d.Signed))
		device, _ := f.Device(ctx, "acme/alice-iphone", "alice")
		var got *vault.Signed
		fetch := func() *vault.Signed {
			fetched, err := at(device).Fetch(ctx)
			if err != nil {
				return nil
			}
			got = fetched.Network
			return got
		}
		Consistently(fetch, "300ms", "50ms").Should(BeNil())
		Expect(d.Signed.Sign(two.Signer)).To(Succeed())
		must(at(two).Share(ctx, &d.Signed))
		Eventually(fetch, "10s", "50ms").ShouldNot(BeNil())
		state := must(device.Sync(ctx))
		changed, at1, err := state.NextNetwork("acme", got, time.Time{})
		Expect(err).NotTo(HaveOccurred())
		Expect(changed.Apps).To(HaveLen(2))
		_, _, err = state.NextNetwork("acme", got, at1)
		Expect(err).To(MatchError(ContainSubstring("not newer")))

		gone := *f.Network
		gone.Organizations = gone.Organizations[:1]
		_, err = client.ChangeNetwork(one, &gone)
		Expect(err).To(MatchError(ContainSubstring("the ledger of partner would be another one, or be gone")))
		forced := must(vault.NewSigned(vault.KindNetwork, one.Origin(), one.Now(), nil, gone))
		Expect(forced.Sign(one.Signer)).To(Succeed())
		Expect(forced.Sign(two.Signer)).To(Succeed())
		_, err = at(one).Share(ctx, forced)
		Expect(err).To(MatchError(ContainSubstring("the ledger of partner would be another one, or be gone")))
	})

	It("tells the administrators who have not signed, once, also after a restart", func(ctx SpecContext) {
		connect(ctx, "acme")
		phone, _ := f.Device(ctx, "acme/alice-iphone", "alice")
		other, _ := f.Device(ctx, "acme/bob-iphone", "bob")
		reaches(ctx, phone, "aaaa")
		reaches(ctx, other, "bbbb")
		one, two := admin("acme/admin-1"), admin("acme/admin-2")
		Expect(at(one).Watch(ctx, "acme/alice-iphone")).To(Succeed())
		Expect(at(two).Watch(ctx, "acme/bob-iphone")).To(Succeed())
		Expect(at(one).Webhook(ctx, hook.URL)).To(Succeed())
		member, _ := f.NewDevice("acme/carol-iphone", "carol")
		d := must(client.Enrol(one, member))
		must(at(one).Share(ctx, &d.Signed))
		Eventually(apple.all, "10s", "50ms").Should(Equal([]string{"draft bbbb"}))
		var text string
		Eventually(hooked, "10s").Should(Receive(&text))
		Expect(text).To(And(ContainSubstring(notify.Texts[notify.Draft]), Not(ContainSubstring("carol")), Not(ContainSubstring("acme"))))
		stop()
		start(ctx)
		Consistently(apple.all, "500ms", "50ms").Should(HaveLen(1))
		Expect(hooked).NotTo(Receive())
		Expect(must(at(two).Fetch(ctx)).Drafts).To(HaveLen(1), "the draft outlives the restart")
	})

	It("tries again later, and forgets an address that is gone", func(ctx SpecContext) {
		connect(ctx, "acme")
		phone, _ := f.Device(ctx, "acme/alice-iphone", "alice")
		reaches(ctx, phone, "aaaa")
		one, two := admin("acme/admin-1"), admin("acme/admin-2")
		Expect(at(two).Watch(ctx, "acme/alice-iphone")).To(Succeed())
		apple.failing(io.ErrUnexpectedEOF)
		share := func(name string) {
			GinkgoHelper()
			member, _ := f.NewDevice(name, "carol")
			must(at(one).Share(ctx, &must(client.Enrol(one, member)).Signed))
		}
		share("acme/carol-iphone")
		Consistently(apple.all, "200ms").Should(BeEmpty())
		apple.failing(nil)
		Eventually(apple.all, "10s", "50ms").Should(HaveLen(1))
		apple.failing(notify.ErrGone)
		share("acme/carol-ipad")
		time.Sleep(300 * time.Millisecond)
		apple.failing(nil)
		Consistently(apple.all, "1s", "50ms").Should(HaveLen(1))
	})

	It("has people look at a grant, whom only an access broker may name", func(ctx SpecContext) {
		connect(ctx, "acme")
		phone, _ := f.Device(ctx, "acme/alice-iphone", "alice")
		other, _ := f.Device(ctx, "acme/bob-iphone", "bob")
		reaches(ctx, phone, "aaaa")
		reaches(ctx, other, "bbbb")
		broker := vault.Member{Organization: "acme", Name: "broker", Role: vault.RoleRequester, SignKey: must(vault.Point(f.Key("acme/broker").Public()))}
		node := f.Node("acme/broker", f.Enrol(ctx, broker))
		Eventually(func() error { return at(node).Alert(ctx, "grant-1", []string{"alice"}) }, "10s", "50ms").Should(Succeed())
		Eventually(apple.all, "10s", "50ms").Should(Equal([]string{"grant aaaa"}))
		Expect(at(phone).Alert(ctx, "grant-2", []string{"bob"})).To(MatchError(ContainSubstring("does not ask for things")))
	})

	It("keeps its keys only encrypted", func(ctx SpecContext) {
		connect(ctx, "acme")
		stop()
		_, err := hub.New(ctx, hub.Options{Directory: directory, Key: keeper.NewLocal([32]byte{2})})
		Expect(err).To(MatchError(ContainSubstring("the hub's key")))
		for _, name := range must(filepath.Glob(filepath.Join(directory, "hub.db*"))) {
			Expect(string(must(os.ReadFile(name)))).NotTo(ContainSubstring("PRIVATE KEY"))
		}
	})

	Describe("joining by three words", func() {
		words := join.Words{"harbor", "violin", "copper"}
		invite := func(ctx context.Context, w join.Words, ready func()) (*vault.Member, error) {
			return at(admin("acme/admin-1")).Invite(ctx, w, join.Invitation{Organization: "acme", Name: "alice-iphone", Person: "alice", Network: *f.Network}, func() error { ready(); return nil })
		}
		device := func(ctx context.Context, w join.Words) (*vault.Member, error) {
			var made *vault.Member
			_, err := remote.Join(ctx, http.DefaultClient, at(admin("acme/admin-1")).Place(), w, func(context.Context, join.Invitation) (*vault.Member, error) {
				m, _ := f.NewDevice("acme/alice-iphone", "alice")
				made = &m
				return made, nil
			})
			return made, err
		}

		It("gives the administrator the keys that the device made", func(ctx SpecContext) {
			connect(ctx, "acme")
			made := make(chan *vault.Member, 1)
			member, err := invite(ctx, words, func() {
				go func() {
					defer GinkgoRecover()
					m, err := device(ctx, words)
					Expect(err).NotTo(HaveOccurred())
					made <- m
				}()
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(member).To(Equal(<-made))
		})

		It("is over after one wrong guess, and the administrator sees it", func(ctx SpecContext) {
			connect(ctx, "acme")
			inviting, end := context.WithTimeout(ctx, 3*time.Second)
			defer end()
			_, err := invite(inviting, words, func() {
				go func() {
					defer GinkgoRecover()
					_, err := device(ctx, join.Words{"harbor", "violin", "acorn"})
					Expect(err).To(MatchError(join.ErrWords))
					_, err = device(ctx, words)
					Expect(err).To(MatchError(ContainSubstring("a device used it already")))
				}()
			})
			Expect(err).To(HaveOccurred())
		})

		It("does not let anybody go through the first words", func(ctx SpecContext) {
			connect(ctx, "acme")
			var err error
			for range 31 {
				_, err = device(ctx, words)
			}
			Expect(err).To(MatchError(ContainSubstring("too many wrong words")))
		})
	})
})
