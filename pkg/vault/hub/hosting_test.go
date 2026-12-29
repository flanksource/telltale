package hub_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/remote"
	"github.com/flanksource/telltale/pkg/vault/hub/wire"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// carry is a transport that does what it says.
type carry func(*http.Request) (*http.Response, error)

func (c carry) RoundTrip(r *http.Request) (*http.Response, error) { return c(r) }

// founder is the app of somebody who begins a vault.
type founder struct {
	key      *ecdsa.PrivateKey
	claimant string
}

func newFounder() *founder {
	GinkgoHelper()
	return &founder{key: must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)), claimant: rand.Text()}
}

var _ = Describe("a hub that hosts ledgers", func() {
	var (
		h         *hub.Hub
		server    *httptest.Server
		directory string
		hosting   hub.Hosting
		now       time.Time
		clock     sync.Mutex
		stop      func()
		chosen    []string
	)
	start := func(ctx context.Context) {
		GinkgoHelper()
		hosting.URL = server.URL
		h = must(hub.New(ctx, hub.Options{Directory: directory, Key: keeper.NewLocal([32]byte{1}), Hosting: &hosting, Organizations: chosen, Client: &http.Client{Timeout: 10 * time.Second}, Interval: 50 * time.Millisecond,
			Now: func() time.Time { clock.Lock(); defer clock.Unlock(); return time.Now().Add(now.Sub(time.Time{})) }}))
		running, cancel := context.WithCancel(context.WithoutCancel(ctx))
		done := make(chan struct{})
		go func() { defer close(done); h.Run(running) }()
		stop = sync.OnceFunc(func() { cancel(); <-done; Expect(h.Close()).To(Succeed()) })
	}
	later := func(d time.Duration) { clock.Lock(); defer clock.Unlock(); now = now.Add(d) }
	BeforeEach(func(ctx SpecContext) {
		directory, hosting, chosen = GinkgoT().TempDir(), hub.Hosting{}, nil
		// A request of the spec before can still be reading it.
		clock.Lock()
		now = time.Time{}
		clock.Unlock()
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
		DeferCleanup(server.Close)
		start(ctx)
		DeferCleanup(func() { stop() })
	})

	reserve := func(ctx context.Context, account, organization string) string {
		GinkgoHelper()
		return must(h.Reserve(ctx, account, organization, ledger.Test)).Ticket
	}
	claim := func(ctx context.Context, f *founder, ticket string) (*wire.Claimed, error) {
		return remote.Claim(ctx, http.DefaultClient, server.URL, wire.Claim{Ticket: ticket, Claimant: f.claimant})
	}
	// network is the first entry that the founder makes, for what the hub gave them.
	network := func(f *founder, c *wire.Claimed) *vault.Network {
		GinkgoHelper()
		genesis := vault.Genesis{Organization: c.Organization, Need: 1, Admins: []vault.Admin{{Name: "alice", Key: must(vault.Point(f.key.Public()))}}}
		o := must(client.Begin{Environment: c.Environment, Genesis: genesis, Key: c.Key, URL: c.URL, Now: time.Now()}.Make())
		return &vault.Network{Organizations: []vault.Organization{*o}}
	}
	begin := func(ctx context.Context, f *founder, ticket string, n *vault.Network) error {
		return remote.Begin(ctx, http.DefaultClient, server.URL, wire.Begin{Claim: wire.Claim{Ticket: ticket, Claimant: f.claimant}, Network: *n})
	}
	node := func(f *founder, n *vault.Network, organization string) *vault.Node {
		GinkgoHelper()
		return must(vault.NewNode(vault.NodeOptions{Network: n, Signer: vault.Signer{Name: organization + "/alice", Key: f.key}, Directory: GinkgoT().TempDir()}))
	}
	// found goes all the way for one organization.
	found := func(ctx context.Context, account, organization string) (*founder, *vault.Network, *vault.Node) {
		GinkgoHelper()
		f, ticket := newFounder(), reserve(ctx, account, organization)
		n := network(f, must(claim(ctx, f, ticket)))
		Expect(begin(ctx, f, ticket, n)).To(Succeed())
		return f, n, node(f, n, organization)
	}
	connect := func(ctx context.Context, n *vault.Node) {
		GinkgoHelper()
		at := remote.Hub{URL: server.URL, HTTP: http.DefaultClient, Node: n}
		member := must(at.Connect(ctx))
		Expect(must(client.Enrol(n, *member)).Record(ctx, n)).To(Succeed())
	}

	It("begins a ledger with the entry that the founder made, and follows it", func(ctx SpecContext) {
		_, n, alice := found(ctx, "user-1", "acme")
		state := must(alice.Sync(ctx))
		Expect(state.Admin("acme/alice")).To(BeTrue())
		connect(ctx, alice)
		at := remote.Hub{URL: server.URL, HTTP: http.DefaultClient, Node: alice}
		Expect(must(at.Fetch(ctx)).Drafts).To(BeEmpty())
		genesis := n.Organizations[0].Ledger.Genesis
		Expect(must(h.Vaults(ctx, "user-1"))).To(HaveExactElements(And(HaveField("Organization", "acme"), HaveField("State", hub.Begun), HaveField("Mark", join.Mark(genesis)), HaveField("Genesis", genesis))))
		Expect(h.Vaults(ctx, "user-2")).To(BeEmpty())
	})

	It("keeps each ledger to its organization, and both through a restart", func(ctx SpecContext) {
		_, _, alice := found(ctx, "user-1", "acme")
		f, partner, other := found(ctx, "user-2", "partner")
		connect(ctx, alice)

		both := *partner
		both.Organizations = append(both.Organizations, alice.Network.Organizations...)
		stranger := node(f, &both, "partner")
		_, err := stranger.Reads("acme").Entries(ctx, 0)
		Expect(err).To(MatchError(ContainSubstring("nobody knows organization partner")))
		requester := func(name string) vault.Member {
			return vault.Member{Organization: "acme", Name: name, Role: vault.RoleRequester, SignKey: must(vault.Point(must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)).Public()))}
		}
		Expect(must(client.Enrol(alice, requester("job"))).Record(ctx, alice)).To(Succeed())

		stop()
		start(ctx)
		Expect(must(alice.Sync(ctx)).Members).To(And(HaveKey("acme/job"), HaveKey("acme/hub")))
		Expect(must(other.Sync(ctx)).Admin("partner/alice")).To(BeTrue())
		Expect(must(client.Enrol(alice, requester("later"))).Record(ctx, alice)).To(Succeed())
		for _, path := range must(filepath.Glob(filepath.Join(directory, "hub.db*"))) {
			Expect(string(must(os.ReadFile(path)))).NotTo(ContainSubstring(f.claimant))
		}
	})

	It("lets organizations share once one adds the other to its network", func(ctx SpecContext) {
		af, an, alice := found(ctx, "user-1", "acme")
		pf, pn, pat := found(ctx, "user-2", "partner")
		connect(ctx, alice)
		connect(ctx, pat)
		for _, one := range []struct {
			node  *vault.Node
			other *vault.Network
		}{{alice, pn}, {pat, an}} {
			next := must(one.node.Network.Add(one.other))
			d := must(client.ChangeNetwork(one.node, next))
			must((remote.Hub{URL: server.URL, HTTP: http.DefaultClient, Node: one.node}).Finish(ctx, &d.Signed))
		}
		shared := node(af, must(an.Add(pn)), "acme")
		Expect(must(shared.Sync(ctx)).Admin("partner/alice")).To(BeTrue())
		member := vault.Member{Organization: "acme", Name: "job", Role: vault.RoleRequester, SignKey: must(vault.Point(must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)).Public()))}
		Expect(must(client.Enrol(shared, member)).Record(ctx, shared)).To(Succeed(), "for both to read")
		theirs := node(pf, must(pn.Add(an)), "partner")
		Expect(must(theirs.Sync(ctx)).Members).To(HaveKey("acme/job"))
	})

	Describe("a ticket", func() {
		It("is for the first who claims it, who can go on after a lost connection", func(ctx SpecContext) {
			f, ticket := newFounder(), reserve(ctx, "user-1", "acme")
			first := must(claim(ctx, f, ticket))
			Expect(must(claim(ctx, f, ticket))).To(Equal(first), "with the same key of the ledger")
			_, err := claim(ctx, newFounder(), ticket)
			Expect(err).To(MatchError(ContainSubstring("somebody else used this code")))
			n := network(f, first)
			Expect(begin(ctx, f, ticket, n)).To(Succeed())
			Expect(begin(ctx, f, ticket, n)).To(Succeed(), "it is the same vault")
			Expect(begin(ctx, f, ticket, network(f, first))).To(MatchError(ContainSubstring("began with another first entry")))
			Expect(begin(ctx, newFounder(), ticket, n)).To(MatchError(ContainSubstring("somebody else used this code")))
		})

		It("is over after ten minutes", func(ctx SpecContext) {
			f, ticket := newFounder(), reserve(ctx, "user-1", "acme")
			n := network(f, must(claim(ctx, f, ticket)))
			later(11 * time.Minute)
			Expect(begin(ctx, f, ticket, n)).To(MatchError(ContainSubstring("this code is over")))
			_, err := claim(ctx, f, "nonsense")
			Expect(err).To(MatchError(ContainSubstring("this code is over")))
			Expect(reserve(ctx, "user-2", "acme")).NotTo(BeEmpty(), "the name is free again")
		})

		It("gives a new code in place of the one before", func(ctx SpecContext) {
			before := reserve(ctx, "user-1", "acme")
			after := reserve(ctx, "user-1", "acme")
			_, err := claim(ctx, newFounder(), before)
			Expect(err).To(MatchError(ContainSubstring("this code is over")))
			Expect(claim(ctx, newFounder(), after)).Error().NotTo(HaveOccurred())
		})

		DescribeTable("begins only what it is for", func(ctx SpecContext, change func(f *founder, n *vault.Network, c *wire.Claimed), why string) {
			f, ticket := newFounder(), reserve(ctx, "user-1", "acme")
			c := must(claim(ctx, f, ticket))
			n := network(f, c)
			change(f, n, c)
			Expect(begin(ctx, f, ticket, n)).To(MatchError(ContainSubstring(why)))
			Expect(must(h.Vaults(ctx, "user-1"))).To(HaveExactElements(HaveField("State", hub.Claimed)))
		},
			Entry("not another organization", func(f *founder, n *vault.Network, c *wire.Claimed) {
				c.Organization = "other"
				*n = *network(f, c)
			}, "not the ledger that this code is for"),
			Entry("not another key", func(f *founder, n *vault.Network, c *wire.Claimed) {
				c.Key = must(ledger.Key(c.Ledger, ledger.NewSeed()))
				*n = *network(f, c)
			}, "not the ledger that this code is for"),
			Entry("not another address", func(_ *founder, n *vault.Network, _ *wire.Claimed) { n.Organizations[0].URL += "x" }, "not the ledger that this code is for"),
			Entry("not a first entry of another", func(_ *founder, n *vault.Network, _ *wire.Claimed) {
				n.Organizations[0].Ledger.Genesis = strings.Repeat("0", 64)
			}, "is not the one that is trusted"),
			Entry("nothing with a partner yet", func(_ *founder, n *vault.Network, _ *wire.Claimed) {
				n.Organizations = append(n.Organizations, n.Organizations[0])
			}, "one organization"),
		)
	})

	It("says which names are taken, or can't be one", func(ctx SpecContext) {
		found(ctx, "user-1", "acme")
		reserve(ctx, "user-1", "soon")
		for name, why := range map[string]string{"acme": "acme is taken", "soon": "soon is taken", "Acme": "lower-case", "a/b": "lower-case", "-a": "lower-case", "": "lower-case"} {
			_, err := h.Reserve(ctx, "user-2", name, ledger.Test)
			Expect(err).To(MatchError(ContainSubstring(why)), name)
		}
		_, err := h.Reserve(ctx, "user-2", "real", ledger.Production)
		Expect(err).To(MatchError(ContainSubstring("not open yet")))
	})

	It("limits what an account can have", func(ctx SpecContext) {
		stop()
		hosting.Vaults = 2
		start(ctx)
		found(ctx, "user-1", "one")
		found(ctx, "user-1", "two")
		_, err := h.Reserve(ctx, "user-1", "three", ledger.Test)
		Expect(err).To(MatchError(ContainSubstring("2 vaults")))
		for i := range 20 {
			reserve(ctx, "user-2", fmt.Sprintf("name-%d", i))
		}
		_, err = h.Reserve(ctx, "user-2", "more", ledger.Test)
		Expect(err).To(MatchError(ContainSubstring("wait an hour")))
	})

	It("stops a full ledger, and still takes that a phone was lost", func(ctx SpecContext) {
		stop()
		hosting.Entries = 3
		start(ctx)
		_, _, alice := found(ctx, "user-1", "acme")
		enrol := func(name string) error {
			m := vault.Member{Organization: "acme", Name: name, Role: vault.RoleRequester, SignKey: must(vault.Point(must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)).Public()))}
			return must(client.Enrol(alice, m)).Record(ctx, alice)
		}
		Expect(errors.Join(enrol("one"), enrol("two"))).To(Succeed())
		Expect(enrol("three")).To(MatchError(ContainSubstring("this ledger is full")))
		Expect(client.Suspend(ctx, alice, "acme/one", "lost")).To(Succeed())
	})

	requester := func(name string) vault.Member {
		GinkgoHelper()
		return vault.Member{Organization: "acme", Name: name, Role: vault.RoleRequester, SignKey: must(vault.Point(must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)).Public()))}
	}

	// connects gives what the hub says to a statement that no honest client makes.
	connects := func(who *vault.Node, n *vault.Network) string {
		GinkgoHelper()
		signed := must(vault.NewSigned(vault.KindConnect, who.Origin(), time.Now(), nil, wire.Connect{Network: *n}))
		Expect(signed.Sign(who.Signer)).To(Succeed())
		answer := must(http.Post(server.URL+wire.Statements, "application/json", bytes.NewReader(must(json.Marshal(signed)))))
		defer func() { Expect(answer.Body.Close()).To(Succeed()) }()
		return string(must(io.ReadAll(answer.Body)))
	}

	Describe("with strangers who mean harm", func() {
		It("goes on while somebody never reads an answer, or never ends a question", func(ctx SpecContext) {
			stop()
			hosting.Bytes = 64 << 20
			start(ctx)
			_, _, alice := found(ctx, "user-1", "acme")
			for i := range 3 {
				m := requester(fmt.Sprintf("job-%d", i))
				m.Name += strings.Repeat("x", 600<<10)
				Expect(must(client.Enrol(alice, m)).Record(ctx, alice)).To(Succeed())
			}
			var header http.Header
			catch := &http.Client{Transport: carry(func(r *http.Request) (*http.Response, error) {
				header = r.Header.Clone()
				return nil, errors.New("caught")
			})}
			caught := must(vault.NewNode(vault.NodeOptions{Network: alice.Network, Signer: alice.Signer, Directory: GinkgoT().TempDir(), Client: catch}))
			_, err := caught.Reads("acme").Entries(ctx, 0)
			Expect(err).To(HaveOccurred())

			address := must(url.Parse(alice.Network.Organizations[0].URL))
			for _, request := range []string{
				"GET " + address.Path + "/v1/ledger/entries?from=0 HTTP/1.1\r\nHost: h\r\nTelltale-Vault-Reader: " + header.Get("Telltale-Vault-Reader") + "\r\n\r\n",
				"POST " + address.Path + "/v1/ledger/entries HTTP/1.1\r\nHost: h\r\nContent-Length: 1000\r\n\r\n{",
			} {
				open := must(net.Dial("tcp", address.Host))
				DeferCleanup(open.Close)
				Expect(open.(*net.TCPConn).SetReadBuffer(1024)).To(Succeed())
				must(open.Write([]byte(request)))
			}
			time.Sleep(300 * time.Millisecond)
			connect(ctx, alice)
			_, _, other := found(ctx, "user-2", "partner")
			Expect(other.Sync(ctx)).Error().NotTo(HaveOccurred())
		}, SpecTimeout(20*time.Second))

		It("starts though one ledger is damaged, which alone does not answer and keeps its name", func(ctx SpecContext) {
			_, n, alice := found(ctx, "user-1", "acme")
			connect(ctx, alice)
			_, _, other := found(ctx, "user-2", "partner")
			stop()
			for _, path := range must(filepath.Glob(filepath.Join(directory, "hosted", "*", "ledger", "entries.jsonl"))) {
				if strings.Contains(string(must(os.ReadFile(path))), n.Organizations[0].Ledger.Genesis) {
					Expect(os.WriteFile(path, []byte("{half"), 0o600)).To(Succeed())
				}
			}
			start(ctx)
			Expect(other.Sync(ctx)).Error().NotTo(HaveOccurred())
			Expect(alice.Sync(ctx)).Error().To(MatchError(ContainSubstring("does not answer now")))
			_, err := h.Reserve(ctx, "user-2", "acme", ledger.Test)
			Expect(err).To(MatchError(ContainSubstring("acme is taken")))
			Expect(h.Vaults(ctx, "user-1")).To(HaveLen(1))
		})

		It("gives nobody the name of an organization that the operator chose", func(ctx SpecContext) {
			f := newFounder()
			theirs := must(client.Begin{Environment: ledger.Test, Genesis: vault.Genesis{Organization: "chosen", Need: 1, Admins: []vault.Admin{{Name: "alice", Key: must(vault.Point(f.key.Public()))}}}, Seed: ledger.NewSeed(), URL: "http://127.0.0.1:1", Now: time.Now()}.Make())
			stop()
			chosen, hosting.Reserved = []string{theirs.Ledger.Genesis}, []string{"telltale"}
			start(ctx)
			_, err := h.Reserve(ctx, "user-1", "telltale", ledger.Test)
			Expect(err).To(MatchError(ContainSubstring("telltale is taken")))

			squatter, ticket := newFounder(), reserve(ctx, "user-1", "chosen")
			n := network(squatter, must(claim(ctx, squatter, ticket)))
			signed := must(vault.NewSigned(vault.KindConnect, theirs.Ledger.Origin, time.Now(), nil, wire.Connect{Network: vault.Network{Organizations: []vault.Organization{*theirs}}}))
			Expect(signed.Sign(vault.Signer{Name: "chosen/alice", Key: f.key})).To(Succeed())
			answer := must(http.Post(server.URL+wire.Statements, "application/json", bytes.NewReader(must(json.Marshal(signed)))))
			Expect(answer.Body.Close()).To(Succeed())
			Expect(answer.StatusCode).To(Equal(http.StatusOK))
			Expect(begin(ctx, squatter, ticket, n)).To(MatchError(ContainSubstring("chosen is taken")))
		})

		It("lets one administrator bring in nobody where two have to sign, and none who left", func(ctx SpecContext) {
			_, _, alice := found(ctx, "user-1", "acme")
			_, partner, _ := found(ctx, "user-2", "partner")
			bob := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
			second := vault.Administrator{Name: "bob", Person: "bob", Key: must(vault.Point(bob.Public()))}
			Expect(second.Accept(alice.Origin(), bob)).To(Succeed())
			Expect(must(client.Administer(ctx, alice, client.Administration{Add: &second, Need: 2})).Record(ctx, alice)).To(Succeed())

			Expect(connects(alice, must(alice.Network.Add(partner)))).To(ContainSubstring("2 administrators have to sign another network"))

			mine := must(vault.NewNode(vault.NodeOptions{Network: alice.Network, Signer: vault.Signer{Name: "acme/bob", Key: bob}, Directory: GinkgoT().TempDir()}))
			d := must(client.Administer(ctx, mine, client.Administration{Remove: "alice", Need: 1}))
			Expect(d.Signed.Sign(alice.Signer)).To(Succeed())
			Expect(d.Record(ctx, mine)).To(Succeed())
			Expect(connects(alice, alice.Network)).To(ContainSubstring("nobody knows acme/alice"), "though her own copy of the network says that she still is")
			connect(ctx, mine)
		})

		It("reaches a few partners at most", func(ctx SpecContext) {
			_, _, alice := found(ctx, "user-1", "acme")
			many := *alice.Network
			many.Organizations = slices.Clone(many.Organizations)
			for i := range 20 {
				o := must(client.Begin{Environment: ledger.Test, Genesis: vault.Genesis{Organization: fmt.Sprintf("p%d", i), Need: 1, Admins: []vault.Admin{{Name: "a", Key: requester("x").SignKey}}}, Seed: ledger.NewSeed(), URL: "http://127.0.0.1:1", Now: time.Now()}.Make())
				many.Organizations = append(many.Organizations, *o)
			}
			Expect(connects(alice, &many)).To(ContainSubstring("a network of 20 organizations"))
		})
	})

	Describe("the page's answer to whether it was their phone", func() {
		It("throws away what somebody else began, with all of it", func(ctx SpecContext) {
			f, ticket := newFounder(), reserve(ctx, "user-1", "acme")
			n := network(f, must(claim(ctx, f, ticket)))
			Expect(begin(ctx, f, ticket, n)).To(Succeed())
			alice := node(f, n, "acme")
			connect(ctx, alice)
			genesis := n.Organizations[0].Ledger.Genesis
			Expect(h.Discard(ctx, "user-2", genesis)).To(MatchError(ContainSubstring("no such vault")))
			Expect(h.Discard(ctx, "user-1", genesis)).To(Succeed())
			Expect(h.Vaults(ctx, "user-1")).To(BeEmpty())
			Expect(begin(ctx, f, ticket, n)).To(MatchError(ContainSubstring("this code is over")))
			_, err := alice.Sync(ctx)
			Expect(err).To(HaveOccurred())
			Expect(must(filepath.Glob(filepath.Join(directory, "hosted", "*")))).To(BeEmpty())
			stop()
			start(ctx)
			found(ctx, "user-1", "acme")
		})

		It("throws it away though the page stops waiting", func(ctx SpecContext) {
			_, n, alice := found(ctx, "user-1", "acme")
			connect(ctx, alice)
			gone, end := context.WithCancel(ctx)
			end()
			Expect(h.Discard(gone, "user-1", n.Organizations[0].Ledger.Genesis)).To(Succeed())
			stop()
			start(ctx)
			Expect(h.Vaults(ctx, "user-1")).To(BeEmpty())
			Expect(reserve(ctx, "user-2", "acme")).NotTo(BeEmpty())
		})

		It("can throw away nothing that was confirmed, or that is an hour old", func(ctx SpecContext) {
			_, n, _ := found(ctx, "user-1", "acme")
			genesis := n.Organizations[0].Ledger.Genesis
			Expect(h.Confirm(ctx, "user-2", genesis)).To(MatchError(ContainSubstring("no such vault")))
			Expect(h.Confirm(ctx, "user-1", genesis)).To(Succeed())
			Expect(must(h.Vaults(ctx, "user-1"))[0].State).To(Equal(hub.Confirmed))
			Expect(h.Discard(ctx, "user-1", genesis)).To(MatchError(ContainSubstring("only an administrator")))
			_, other, _ := found(ctx, "user-1", "old")
			later(2 * time.Hour)
			Expect(h.Discard(ctx, "user-1", other.Organizations[0].Ledger.Genesis)).To(MatchError(ContainSubstring("only an administrator")))
		})
	})
})
