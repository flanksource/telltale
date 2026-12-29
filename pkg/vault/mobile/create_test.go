package mobile_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	"github.com/flanksource/telltale/pkg/vault/mobile"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/sample"
)

// interposer is somebody between a phone and its hub.
type interposer func(w http.ResponseWriter, r *http.Request, next http.Handler)

// founder is a phone with a key to administer too.
type founder struct {
	*phone
	admin *ecdsa.PrivateKey
	// ctx ends what the app stops.
	ctx context.Context
}

func newFounder() *founder {
	GinkgoHelper()
	f := &founder{phone: newPhone(GinkgoT().TempDir()), admin: must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))}
	f.identity.Administrator, f.identity.AdminKey = "acme/alice", must(vault.Point(f.admin.Public()))
	return f
}

func (f *founder) use(key mobile.Key, in []byte) ([]byte, error) {
	if key != mobile.AdminKey && key != mobile.AdminHourKey {
		return f.phone.use(key, in)
	}
	f.uses[key]++
	if f.refuses != nil {
		return nil, f.refuses
	}
	return f.admin.Sign(rand.Reader, in, crypto.SHA256)
}

// ask fills in the identity, and reads the value into something.
func (f *founder) ask(r mobile.Request, into any) error {
	GinkgoHelper()
	ctx := f.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	r.Identity = f.identity
	var answer struct {
		Value json.RawMessage `json:"value"`
		Error string          `json:"error"`
	}
	Expect(json.Unmarshal(mobile.Do(ctx, must(json.Marshal(r)), f.use), &answer)).To(Succeed())
	if answer.Error != "" {
		return errors.New(answer.Error)
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(answer.Value, into)
}

var _ = Describe("a phone that begins a vault", func() {
	var (
		h      *hub.Hub
		server *httptest.Server
		apple  *authority.Authority
		// between changes what goes to the hub, and what comes back.
		between atomic.Pointer[interposer]
	)
	interpose := func(how interposer) {
		if how == nil {
			between.Store(nil)
			return
		}
		between.Store(&how)
	}
	BeforeEach(func(ctx SpecContext) {
		apple = must(authority.New("apple"))
		interpose(nil)
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if how := between.Load(); how != nil {
				(*how)(w, r, h)
				return
			}
			h.ServeHTTP(w, r)
		}))
		DeferCleanup(server.Close)
		h = must(hub.New(ctx, hub.Options{Directory: GinkgoT().TempDir(), Key: keeper.NewLocal([32]byte{1}), Hosting: &hub.Hosting{URL: server.URL}, Client: &http.Client{Timeout: 10 * time.Second}, Interval: 50 * time.Millisecond}))
		running, cancel := context.WithCancel(context.WithoutCancel(ctx))
		done := make(chan struct{})
		go func() { defer close(done); h.Run(running) }()
		DeferCleanup(func() { cancel(); <-done; Expect(h.Close()).To(Succeed()) })
	})

	link := func(ctx context.Context) string {
		GinkgoHelper()
		return server.URL + "/start#" + must(h.Reserve(ctx, "user-1", "acme", ledger.Test)).Ticket
	}
	// create is what the app asks once somebody agreed.
	create := func(f *founder) mobile.Request {
		GinkgoHelper()
		if f.member.Device == nil {
			f.member.Device = &vault.Device{Platform: vault.Simulated, AppID: sample.AppID, Attestation: must(apple.Apple(authority.App{ID: sample.AppID, ClientDataHash: must(f.member.ClientDataHash()), Category: 3, At: time.Now()}))}
		}
		return mobile.Request{Op: "create", Enrol: &f.member, Emulated: &vault.Emulated{Apple: string(apple.PEM()), Nitro: string(apple.PEM()), Web: string(apple.PEM())}}
	}
	begun := func(ctx context.Context) (*founder, *mobile.Created) {
		GinkgoHelper()
		f, made := newFounder(), &mobile.Created{}
		var claimed mobile.Claimed
		Expect(f.ask(mobile.Request{Op: "claim", Link: link(ctx)}, &claimed)).To(Succeed())
		Expect(claimed).To(Equal(mobile.Claimed{Hub: server.URL, Organization: "acme", Environment: "test"}))
		f.identity.Hub = claimed.Hub
		Expect(f.uses).To(BeEmpty())
		Expect(f.ask(create(f), made)).To(Succeed())
		return f, made
	}

	It("goes from the code to a vault that the page can compare", func(ctx SpecContext) {
		f, made := begun(ctx)
		vaults := must(h.Vaults(ctx, "user-1"))
		Expect(vaults).To(HaveLen(1))
		Expect(made).To(Equal(&mobile.Created{Organization: "acme", Environment: "test", Genesis: vaults[0].Genesis, Mark: vaults[0].Mark, Cautions: []string{"If alice loses their key, nobody can manage this vault again."}}))
		Expect(f.uses).NotTo(Or(HaveKey(mobile.SignKey), HaveKey(mobile.ShareKey), HaveKey(mobile.HourKey)), "one face for all of it")

		_, err := f.do("join", "", "")
		Expect(err).NotTo(HaveOccurred())
		_, err = f.do("log", "", "")
		Expect(err).NotTo(HaveOccurred())
		var is mobile.Administration
		Expect(f.ask(mobile.Request{Op: "administrators"}, &is)).To(Succeed())
		Expect(is).To(Equal(mobile.Administration{Organization: "acme", Need: 1, Admins: []mobile.Admin{{Name: "alice", Person: "alice", Me: true}},
			Cautions: []string{"If alice loses their key, nobody can manage this vault again."}}))
	})

	It("makes the same vault again when it is asked again, also after each lost answer", func(ctx SpecContext) {
		f := newFounder()
		code := link(ctx)
		lost := ""
		interpose(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
			key := r.Method + " " + r.URL.Path
			times := 1
			if strings.HasSuffix(key, "/entries") {
				times = 2 // of the phone, and of the hub
			}
			if r.Method == http.MethodPost && strings.Count(lost, key+"\n") < times {
				lost += key + "\n"
				next.ServeHTTP(httptest.NewRecorder(), r)
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			next.ServeHTTP(w, r)
		})
		var claimed mobile.Claimed
		Eventually(func() error { return f.ask(mobile.Request{Op: "claim", Link: code}, &claimed) }).Should(Succeed())
		var made, again mobile.Created
		Eventually(func() error { return f.ask(create(f), &made) }).WithTimeout(20 * time.Second).Should(Succeed())
		Expect(strings.Count(lost, "\n")).To(Equal(5), lost)
		Expect(f.ask(create(f), &again)).To(Succeed())
		Expect(again).To(Equal(made))
		Expect(must(h.Vaults(ctx, "user-1"))).To(HaveExactElements(HaveField("Genesis", made.Genesis)))
		Expect(filepath.Join(f.identity.Directory, "creating.json")).NotTo(BeAnExistingFile(), "the code and its secret are of no use any more")
	})

	It("begins nothing without a face, and nothing over another vault", func(ctx SpecContext) {
		f := newFounder()
		Expect(f.ask(create(f), nil)).To(MatchError(ContainSubstring("scan the code")))
		Expect(f.ask(mobile.Request{Op: "claim", Link: link(ctx)}, nil)).To(Succeed())
		f.refuses = errors.New("Face ID was cancelled")
		Expect(f.ask(create(f), nil)).To(MatchError(ContainSubstring("Face ID was cancelled")))
		Expect(must(h.Vaults(ctx, "user-1"))).To(HaveExactElements(HaveField("State", hub.Claimed)), "the hub has no vault")
		Expect(f.identity.Network).NotTo(BeAnExistingFile())
		f.refuses = nil
		Expect(f.ask(create(f), nil)).To(Succeed())
		Expect(f.ask(mobile.Request{Op: "claim", Link: server.URL + "/start#other"}, nil)).To(MatchError(ContainSubstring("has a vault already")))
	})

	It("goes on though the hub forgot the code, and takes another where there is no vault", func(ctx SpecContext) {
		begins := func(status int, runs bool) {
			interpose(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
				if r.URL.Path != wire.Ledgers {
					next.ServeHTTP(w, r)
					return
				}
				if runs {
					next.ServeHTTP(httptest.NewRecorder(), r)
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"this code is over"}`))
			})
		}
		f := newFounder()
		Expect(f.ask(mobile.Request{Op: "claim", Link: link(ctx)}, nil)).To(Succeed())
		begins(http.StatusBadGateway, false)
		Expect(f.ask(create(f), nil)).NotTo(Succeed())
		Expect(f.ask(mobile.Request{Op: "claim", Link: server.URL + "/start#other"}, nil)).To(MatchError(ContainSubstring("did not finish it")), "the hub may have it")
		begins(http.StatusNotFound, false)
		Expect(f.ask(create(f), nil)).To(MatchError(ContainSubstring("this code is over")))
		Expect(f.ask(mobile.Request{Op: "claim", Link: link(ctx)}, nil)).To(Succeed())
		begins(http.StatusNotFound, true)
		Expect(f.ask(create(f), nil)).To(Succeed())
	})

	DescribeTable("takes only the code of a hub", func(link string) {
		Expect(newFounder().ask(mobile.Request{Op: "claim", Link: link}, nil)).To(MatchError(ContainSubstring("not a code to begin a vault")))
	},
		Entry("in the clear", "http://hub.example.com/start#abc"),
		Entry("with a name before the host", "https://hub.example.com@other.example.com/start#abc"),
		Entry("without a code", "https://hub.example.com/start"),
		Entry("of another page", "https://hub.example.com/other#abc"),
		Entry("of an invite", "telltale-vault:join?hub=x"),
	)

	Describe("at a hub that lies", func() {
		// change rewrites a JSON body.
		change := func(body []byte, how func(map[string]any)) []byte {
			GinkgoHelper()
			var value map[string]any
			Expect(json.Unmarshal(body, &value)).To(Succeed())
			how(value)
			return must(json.Marshal(value))
		}
		answers := func(path string, how func(map[string]any)) {
			interpose(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
				defer GinkgoRecover()
				if r.URL.Path != path {
					next.ServeHTTP(w, r)
					return
				}
				answer := httptest.NewRecorder()
				next.ServeHTTP(answer, r)
				w.WriteHeader(answer.Code)
				_, _ = w.Write(change(answer.Body.Bytes(), how))
			})
		}
		refused := func(ctx context.Context, want string) {
			GinkgoHelper()
			f := newFounder()
			Expect(f.ask(mobile.Request{Op: "claim", Link: link(ctx)}, nil)).To(Succeed())
			Expect(f.ask(create(f), nil)).To(MatchError(ContainSubstring(want)))
			Expect(f.identity.Network).NotTo(BeAnExistingFile())
		}

		It("finds that the vault began with another entry", func(ctx SpecContext) {
			interpose(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
				defer GinkgoRecover()
				if r.URL.Path == wire.Ledgers {
					var b wire.Begin
					Expect(json.Unmarshal(must(io.ReadAll(r.Body)), &b)).To(Succeed())
					o := b.Network.Organizations[0]
					alice := must(vault.NewState(&b.Network, nil)).Administration("acme").Admins[0].Key
					mallory := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
					theirs := must(client.Begin{Environment: ledger.Test, Genesis: vault.Genesis{Organization: "acme", Need: 1, Admins: []vault.Admin{{Name: "alice", Key: alice}, {Name: "mallory", Key: must(vault.Point(mallory.Public()))}}}, Key: o.Ledger.Key, URL: o.URL, Now: time.Now()}.Make())
					b.Network.Organizations[0] = *theirs
					r.Body = io.NopCloser(bytes.NewReader(must(json.Marshal(b))))
				}
				next.ServeHTTP(w, r)
			})
			refused(ctx, "does not begin with the entry that is trusted")
		})

		It("finds that the ledger signs with another key", func(ctx SpecContext) {
			var real string
			other := must(ledger.Key(ledger.Origin(ledger.Test, "acme"), ledger.NewSeed()))
			interpose(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
				defer GinkgoRecover()
				switch r.URL.Path {
				case wire.Claims:
					answer := httptest.NewRecorder()
					next.ServeHTTP(answer, r)
					_, _ = w.Write(change(answer.Body.Bytes(), func(c map[string]any) { real = c["key"].(string); c["key"] = other }))
					return
				case wire.Ledgers:
					r.Body = io.NopCloser(bytes.NewReader(change(must(io.ReadAll(r.Body)), func(b map[string]any) {
						b["network"].(map[string]any)["organizations"].([]any)[0].(map[string]any)["ledger"].(map[string]any)["key"] = real
					})))
				}
				next.ServeHTTP(w, r)
			})
			refused(ctx, "checkpoint")
		})

		It("does not enrol it in place of the phone, or as an administrator", func(ctx SpecContext) {
			for _, name := range []string{"alice-iphone", "alice", "bob"} {
				answers(wire.Statements, func(answer map[string]any) { answer["member"].(map[string]any)["name"] = name })
				f := newFounder()
				Expect(f.ask(mobile.Request{Op: "claim", Link: server.URL + "/start#" + must(h.Reserve(ctx, "user-"+name, "acme", ledger.Test)).Ticket}, nil)).To(Succeed())
				Expect(f.ask(create(f), nil)).To(MatchError(ContainSubstring("the hub wants to be hub acme/" + name)))
				Expect(h.Discard(ctx, "user-"+name, must(h.Vaults(ctx, "user-"+name))[0].Genesis)).To(Succeed())
			}
		})

		It("does not take a ledger of another name or place", func(ctx SpecContext) {
			for field, value := range map[string]string{"organization": "partner", "url": "https://ledger.example.com/ledgers/test/acme"} {
				answers(wire.Claims, func(answer map[string]any) { answer[field] = value })
				Expect(newFounder().ask(mobile.Request{Op: "claim", Link: link(ctx)}, nil)).To(MatchError(ContainSubstring("not its own")))
			}
		})
	})

	Describe("with others who administer it", func() {
		// invited has somebody join by words, as an administrator.
		invited := func(f, other *founder, name, person string, need int) *vault.Administrator {
			GinkgoHelper()
			var words mobile.Words
			Expect(f.ask(mobile.Request{Op: "words"}, &words)).To(Succeed())
			var newcomer vault.Administrator
			var waiting sync.WaitGroup
			var inviting error
			waiting.Go(func() {
				defer GinkgoRecover()
				inviting = f.ask(mobile.Request{Op: "invite", Words: words.Words, ID: name, Person: person, Change: &client.Administration{Need: need}}, &newcomer)
			})
			var met mobile.Met
			by := mobile.Request{Op: "meet", Link: words.Link}
			if person == "bob" {
				by = mobile.Request{Op: "meet", Hub: server.URL, Organization: "acme", Words: words.Words}
			}
			Eventually(func() error { return other.ask(by, &met) }).WithTimeout(10 * time.Second).Should(Succeed())
			waiting.Wait()
			Expect(inviting).NotTo(HaveOccurred())
			Expect(met).To(Equal(mobile.Met{Administrator: "acme/" + name, Person: person, Hub: server.URL, Environment: "test"}))
			other.identity.Administrator, other.identity.Hub = met.Administrator, met.Hub
			return &newcomer
		}
		blank := func() *founder {
			f := newFounder()
			f.identity.Name, f.identity.SignKey, f.identity.ShareKey, f.identity.Administrator = "", nil, nil, ""
			return f
		}
		names := func(f *founder) (all []string) {
			GinkgoHelper()
			var is mobile.Administration
			Expect(f.ask(mobile.Request{Op: "administrators"}, &is)).To(Succeed())
			for _, admin := range is.Admins {
				all = append(all, admin.Name)
			}
			return all
		}

		It("adds one by three words, who then removes the first", func(ctx SpecContext) {
			alice, _ := begun(ctx)
			bob := blank()
			newcomer := invited(alice, bob, "bob", "bob", 0)
			Expect(newcomer.Key).To(Equal(bob.identity.AdminKey))
			var joined mobile.Joining
			Expect(bob.ask(mobile.Request{Op: "joined"}, &joined)).To(Succeed())
			Expect(joined).To(Equal(mobile.Joining{Met: mobile.Met{Administrator: "acme/bob", Person: "bob", Hub: server.URL, Environment: "test"}, Need: 1}), "also for an app that did not hear the first answer")
			Expect(bob.ask(mobile.Request{Op: "claim", Link: server.URL + "/start#other"}, nil)).To(MatchError(ContainSubstring("waits to administer")))
			var review mobile.Review
			Expect(alice.ask(mobile.Request{Op: "review", Change: &client.Administration{Add: newcomer, Need: 2}}, &review)).To(Succeed())
			Expect(review).To(Equal(mobile.Review{Changes: []string{"Adds bob, who is bob.", "Has 2 people sign from then on, and not 1."}, Cautions: []string{"Everybody has to sign, so if one person loses their keys, nobody can manage this vault again."}}))
			other := *newcomer
			other.Person = "mallory"
			Expect(alice.ask(mobile.Request{Op: "administer", Change: &client.Administration{Add: &other}}, nil)).To(MatchError(ContainSubstring("not who answered")))

			var outcome struct{ ID, Waits string }
			Expect(alice.ask(mobile.Request{Op: "administer", Change: &client.Administration{Add: newcomer}}, &outcome)).To(Succeed())
			Expect(outcome.Waits).To(BeEmpty())
			Eventually(func() bool {
				Expect(bob.ask(mobile.Request{Op: "joined"}, &joined)).To(Succeed())
				return joined.Joined
			}).WithTimeout(10 * time.Second).Should(BeTrue())
			Expect(names(bob)).To(Equal([]string{"alice", "bob"}))
			again := *bob.phone
			again.identity.Administrator = ""
			Expect((&founder{phone: &again, admin: bob.admin}).ask(mobile.Request{Op: "joined"}, &joined)).To(Succeed(), "for an app that stopped before it saved who it is")
			Expect(joined.Met.Administrator).To(Equal("acme/bob"))
			Expect(bob.ask(mobile.Request{Op: "unjoin"}, nil)).To(Succeed())
			Expect(bob.do("log", "", "")).To(HaveKey("ledgers"), "without being a device")
			_, err := bob.do("approve", "x", "")
			Expect(err).To(MatchError(ContainSubstring("holds no share")))
			Expect(alice.ask(mobile.Request{Op: "invite", Words: "abacus abdomen abide", ID: "bob", Person: "robert"}, nil)).To(MatchError(ContainSubstring("bob administers already")))

			Expect(bob.ask(mobile.Request{Op: "administer", Change: &client.Administration{Remove: "alice", Reason: "a lost phone"}}, &outcome)).To(Succeed())
			Expect(names(bob)).To(Equal([]string{"bob"}))
			Expect(names(alice)).To(Equal([]string{"bob"}), "her phone still reads as a device")
			Expect(alice.ask(mobile.Request{Op: "administer", Change: &client.Administration{Remove: "bob"}}, nil)).NotTo(Succeed())
		})

		It("has two phones sign where two have to", func(ctx SpecContext) {
			alice, _ := begun(ctx)
			bob, carla := blank(), blank()
			Expect(alice.ask(mobile.Request{Op: "administer", Change: &client.Administration{Add: invited(alice, bob, "bob", "bob", 2), Need: 2}}, nil)).To(Succeed())
			Eventually(func() bool {
				var joined mobile.Joining
				Expect(bob.ask(mobile.Request{Op: "joined"}, &joined)).To(Succeed())
				return joined.Joined
			}).WithTimeout(10 * time.Second).Should(BeTrue())

			var outcome struct{ ID, Waits string }
			Expect(alice.ask(mobile.Request{Op: "administer", Change: &client.Administration{Add: invited(alice, carla, "carla", "carla", 0), Reason: "a third"}}, &outcome)).To(Succeed())
			Expect(outcome.Waits).To(ContainSubstring("1 of the 2"))
			Expect(names(alice)).To(Equal([]string{"alice", "bob"}))

			var drafts []mobile.Draft
			Expect(bob.ask(mobile.Request{Op: "drafts"}, &drafts)).To(Succeed())
			Expect(drafts).To(HaveExactElements(And(HaveField("ID", outcome.ID), HaveField("About", "alice, bob, carla, and 2 of them have to sign"), HaveField("Changes", []string{"Adds carla, who is carla."}), HaveField("Reason", "a third"), HaveField("Signed", []string{"acme/alice"}), HaveField("CanSign", true))))
			Expect(bob.ask(mobile.Request{Op: "sign", ID: outcome.ID[:12]}, nil)).To(MatchError(ContainSubstring("whole ID")))
			Expect(bob.ask(mobile.Request{Op: "sign", ID: outcome.ID}, &outcome)).To(Succeed())
			Expect(names(alice)).To(Equal([]string{"alice", "bob", "carla"}))
		})

		It("shows no signature that the hub made up, and counts none", func(ctx SpecContext) {
			alice, _ := begun(ctx)
			bob := blank()
			Expect(alice.ask(mobile.Request{Op: "administer", Change: &client.Administration{Add: invited(alice, bob, "bob", "bob", 2), Need: 2}}, nil)).To(Succeed())

			// The hub wants its own key to be bob's.
			mallory := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
			madeUp := vault.Signature{By: "acme/bob", Value: []byte("no signature")}
			network := must(vault.LoadNetwork(alice.identity.Network))
			origin := network.Organizations[0].Ledger.Origin
			theirs := vault.Administrator{Name: "bob", Person: "bob", Key: must(vault.Point(mallory.Public()))}
			Expect(theirs.Accept(origin, mallory)).To(Succeed())
			swap := must(vault.NewSigned(vault.KindAdministrators, origin, time.Now(), []string{"acme"}, vault.Administrators{Revision: 2, Need: 2, Reason: "a new phone",
				Admins: []vault.Administrator{{Name: "alice", Person: "alice", Key: alice.identity.AdminKey}, theirs}}))
			swap.Signatures = []vault.Signature{madeUp}
			answersOf := func(how func(map[string]any)) {
				interpose(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
					defer GinkgoRecover()
					if r.URL.Path != wire.Statements {
						next.ServeHTTP(w, r)
						return
					}
					answer := httptest.NewRecorder()
					next.ServeHTTP(answer, r)
					var value map[string]any
					if json.Unmarshal(answer.Body.Bytes(), &value) == nil && value != nil {
						how(value)
						_, _ = w.Write(must(json.Marshal(value)))
						return
					}
					w.WriteHeader(answer.Code)
					_, _ = w.Write(answer.Body.Bytes())
				})
			}
			answersOf(func(value map[string]any) { value["drafts"] = []any{swap} })
			var drafts []mobile.Draft
			Expect(alice.ask(mobile.Request{Op: "drafts"}, &drafts)).To(Succeed())
			Expect(drafts).To(HaveExactElements(And(HaveField("Changes", []string{"Replaces the key of bob. Ask them whether the new one is theirs."}), HaveField("Signed", BeEmpty()), HaveField("Waits", "the signature of acme/bob is wrong"), HaveField("CanSign", false))))
			Expect(alice.ask(mobile.Request{Op: "sign", ID: swap.ID()}, nil)).To(MatchError(ContainSubstring("the signature of acme/bob is wrong")))

			answersOf(func(value map[string]any) {
				if shared, is := value["signed"].(map[string]any); is {
					shared["signatures"] = append(shared["signatures"].([]any), madeUp)
				}
			})
			Expect(alice.ask(mobile.Request{Op: "administer", Change: &client.Administration{Remove: "bob", Need: 1}}, nil)).To(MatchError(ContainSubstring("the signature of acme/bob is wrong")))
			interpose(nil)
			Expect(names(alice)).To(Equal([]string{"alice", "bob"}))
		})

		It("lets a phone that has the vault administer it too, and believe no other ledger for that", func(ctx SpecContext) {
			alice, _ := begun(ctx)
			copied := *alice.phone
			second := founder{phone: &copied}
			second.admin = must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
			second.identity.AdminKey, second.identity.Administrator = must(vault.Point(second.admin.Public())), ""
			second.identity.Directory = GinkgoT().TempDir()
			second.identity.Network = filepath.Join(second.identity.Directory, "network.yaml")
			Expect(os.WriteFile(second.identity.Network, must(os.ReadFile(alice.identity.Network)), 0o600)).To(Succeed())
			newcomer := invited(alice, &second, "alice-2", "alice", 0)

			// As if whoever invited had one more organization in their network.
			path := filepath.Join(second.identity.Directory, "joining.json")
			var waiting map[string]any
			Expect(json.Unmarshal(must(os.ReadFile(path)), &waiting)).To(Succeed())
			evil := must(client.Begin{Environment: ledger.Test, Genesis: vault.Genesis{Organization: "evil", Need: 1, Admins: []vault.Admin{{Name: "x", Key: alice.identity.AdminKey}}}, Seed: ledger.NewSeed(), URL: "http://127.0.0.1:1", Now: time.Now()}.Make())
			network := waiting["network"].(map[string]any)
			network["organizations"] = append(network["organizations"].([]any), evil)
			Expect(os.WriteFile(path, must(json.Marshal(waiting)), 0o600)).To(Succeed())

			Expect(alice.ask(mobile.Request{Op: "administer", Change: &client.Administration{Add: newcomer}}, nil)).To(Succeed())
			Eventually(func() bool {
				var joined mobile.Joining
				Expect(second.ask(mobile.Request{Op: "joined"}, &joined)).To(Succeed())
				return joined.Joined
			}).WithTimeout(10 * time.Second).Should(BeTrue())
			after := must(vault.LoadNetwork(second.identity.Network))
			Expect(after.Everybody()).To(Equal([]string{"acme"}))
			Expect(after.Organizations[0].Administrators).To(HaveLen(1))
			Expect(names(&second)).To(Equal([]string{"alice", "alice-2"}))
		})

		It("finds out when the hub names another vault for the words", func(ctx SpecContext) {
			alice, made := begun(ctx)
			var words mobile.Words
			Expect(alice.ask(mobile.Request{Op: "words"}, &words)).To(Succeed())
			inviting, limited := make(chan error, 1), *alice
			var stop func()
			limited.ctx, stop = context.WithCancel(ctx)
			go func() {
				defer GinkgoRecover()
				inviting <- limited.ask(mobile.Request{Op: "invite", Words: words.Words, ID: "bob", Person: "bob"}, nil)
			}()
			interpose(func(w http.ResponseWriter, r *http.Request, next http.Handler) {
				if strings.HasPrefix(r.URL.Path, wire.Places) {
					_, _ = w.Write(must(json.Marshal([]join.Place{{Ledger: ledger.Origin(ledger.Test, "acme"), Genesis: strings.Repeat("0", len(made.Genesis))}})))
					return
				}
				next.ServeHTTP(w, r)
			})
			bob, by := blank(), mobile.Request{Op: "meet", Hub: server.URL, Organization: "acme", Words: words.Words}
			Eventually(func() string { return bob.ask(by, nil).Error() }).WithTimeout(10 * time.Second).Should(ContainSubstring(join.ErrWords.Error()))
			stop()
			Expect(<-inviting).To(MatchError(Or(ContainSubstring("nobody answered"), ContainSubstring("context canceled"))), "it was stopped while it waited, or while it still sent")
			Expect(filepath.Join(bob.identity.Directory, "joining.json")).NotTo(BeAnExistingFile())
			by.Organization = "nobody"
			interpose(nil)
			Expect(bob.ask(by, nil)).To(MatchError(ContainSubstring("no organization nobody")))
		})

		It("takes no invite for a device, or to a second vault", func(ctx SpecContext) {
			alice, _ := begun(ctx)
			Expect(alice.ask(mobile.Request{Op: "meet", Link: "telltale-vault:join?genesis=abc&hub=" + server.URL + "&ledger=telltale-vault/test/other&words=abacus+abdomen+abide"}, nil)).To(MatchError(ContainSubstring("another vault")))
			network := must(vault.LoadNetwork(alice.identity.Network))
			at := remote.Hub{URL: server.URL, HTTP: http.DefaultClient, Node: must(vault.NewNode(vault.NodeOptions{Network: network, Signer: vault.Signer{Name: "acme/alice", Key: alice.admin}, Directory: GinkgoT().TempDir()}))}
			words, inviting := must(join.NewWords()), make(chan error, 1)
			ready := make(chan struct{})
			limited, stop := context.WithCancel(ctx)
			go func() {
				_, err := at.Invite(limited, words, join.Invitation{Organization: "acme", Name: "bob-iphone", Person: "bob", Network: *network}, func() error { close(ready); return nil })
				inviting <- err
			}()
			Eventually(ready).WithTimeout(10 * time.Second).Should(BeClosed())
			bob := blank()
			Expect(bob.ask(mobile.Request{Op: "meet", Link: join.Link(at.Place(), words)}, nil)).To(MatchError(ContainSubstring("for a device")))
			stop()
			Expect(<-inviting).To(HaveOccurred())
			for _, f := range []*founder{alice, bob} {
				Expect(filepath.Join(f.identity.Directory, "joining.json")).NotTo(BeAnExistingFile())
			}
		})
	})
})
