package executor_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// app is a GitHub App, and what GitHub was asked with its proofs.
type app struct {
	*scene
	key   *rsa.PrivateKey
	asked []string
}

func newApp(groups ...policy.Group) *app {
	GinkgoHelper()
	a := &app{scene: newScene(policy.Group{Name: "people", Need: 2, Members: []string{"alice-1", "bob"}}), key: must(rsa.GenerateKey(rand.Reader, 2048))}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GitHub checks the time by its own clock, which is the vault's here.
		_, err := jwt.Parse(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), func(*jwt.Token) (any, error) { return &a.key.PublicKey, nil },
			jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("123456"), jwt.WithIssuedAt(), jwt.WithExpirationRequired(), jwt.WithTimeFunc(a.vault.Node.Now))
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		a.asked = append(a.asked, r.URL.Path+" "+string(body))
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"token":"ghs_test","expires_at":"2030-01-01T00:00:00Z"}`)
	}))
	DeferCleanup(server.Close)
	a.vault.Outside = server.Client()
	a.force(a.policy(server.URL, groups), "watcher-2")
	Expect(must(client.Put(a.ctx, a.org.Admin, "app-key", a.pem())).Record(a.ctx, a.org.Admin)).To(Succeed())
	return a
}

func (a *app) pem() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(a.key)})
}

func (a *app) policy(url string, groups []policy.Group) policy.VaultPolicy {
	return policy.VaultPolicy{ObjectMeta: metav1.ObjectMeta{Name: "app"}, Spec: policy.Spec{Revision: 1, Organizations: []string{"acme"}, Secrets: []string{"app-key"}, Groups: groups, Threshold: true, AcceptSingleProvider: true, Vaults: "cloud",
		Trust:     []policy.Trust{{Name: "cloud", Checks: []string{policy.CheckIdentity, policy.CheckMeasurements}, Measurements: []policy.Measurement{{Release: "v1", PCRs: release}}, Observers: policy.Observers{Need: 1}, MaxAge: "3h"}},
		Executors: policy.Executors{Trust: "cloud", Members: []string{"cloud"}},
		Operations: []policy.Operation{{Name: "token", Kind: policy.Issue, Policy: `@id("demo") permit (principal, action, resource) when { context.repository == "gavel-demo" };`,
			GitHub: &policy.GitHub{API: url, AppID: "123456", InstallationID: "7", Permissions: map[string]string{"contents": "read"}}}}}}
}

func (a *app) want(repository string) *client.Asked {
	GinkgoHelper()
	asked := must(client.Ask(a.ctx, a.org.Admin, client.Wish{Secret: "app-key", Operation: "token", Input: map[string]any{"repository": repository}, Reason: "a job"}))
	Expect(a.vault.Step(a.ctx)).To(Succeed())
	return asked
}

// later moves the vault's clock.
func (a *app) later(by time.Duration) {
	a.vault.Node.Now = func() time.Time { return time.Now().Add(by) }
}

var _ = Describe("a vault whose holders sign", func() {
	groups := []policy.Group{{Name: "people", Need: 2, Members: []string{"alice-1", "bob", "carol"}}, {Name: "clouds", Need: 1, Members: []string{"cloud"}}}
	const token = `{"token":"ghs_test","expires_at":"2030-01-01T00:00:00Z"}`

	It("gets a GitHub token once a quorum of every group signed, for that repository alone", func() {
		a := newApp(groups...)
		asked := a.want("gavel-demo")
		a.approve(asked, "alice-1")
		Expect(a.vault.Step(a.ctx)).To(Succeed())
		Expect(a.asked).To(BeEmpty())
		a.approve(asked, "carol")
		Expect(a.vault.Step(a.ctx)).To(Succeed())
		Expect(a.vault.Step(a.ctx)).To(Succeed())
		Expect(a.result(asked)).To(MatchJSON(token))
		Expect(a.asked).To(Equal([]string{`/app/installations/7/access_tokens {"permissions":{"contents":"read"},"repositories":["gavel-demo"]}`}))
	})

	It("has no key in what is stored, and no share in what holders send", func() {
		a := newApp(groups...)
		asked := a.want("gavel-demo")
		state := must(a.org.Admin.Sync(a.ctx))
		sealed := state.Envelopes["app-key"].Body
		Expect(sealed.Signs()).To(BeTrue())
		Expect(sealed.Ciphertext).To(BeEmpty())
		text := must(json.Marshal(sealed))
		Expect(string(text)).NotTo(ContainSubstring("PRIVATE KEY"))

		c := must(client.Find(a.ctx, a.people["bob"].node, asked.ID))
		offer := c.Offers()[0]
		released := must(c.Release(a.ctx, "acme/bob", a.people["bob"].share, offer))
		_, err := sealed.Open(a.people["bob"].share, []byte(offer), []envelope.Released{*released})
		Expect(err).To(MatchError(ContainSubstring("the envelope is of suite")))
		_, err = sealed.Release("bob", a.people["bob"].share, a.people["carol"].share.PublicKey().Bytes(), []byte(offer))
		Expect(err).To(MatchError(ContainSubstring("the envelope is of suite")))
	})

	It("asks nobody to sign what the policy does not permit", func() {
		a := newApp(groups...)
		asked := a.want("another")
		Expect(client.Approve(a.ctx, a.people["bob"].node, http.DefaultClient, a.people["bob"].share, asked.ID)).To(MatchError(ContainSubstring("no rule of operation token permits it")))
		Expect(a.asked).To(BeEmpty())
	})

	It("has a note that GitHub takes minutes after the holders signed", func() {
		a := newApp(policy.Group{Name: "people", Need: 2, Members: []string{"alice-1", "bob"}})
		asked := a.want("gavel-demo")
		// Package github tests the rest of the hour. A ledger is only current for minutes.
		a.approve(asked, "alice-1", "bob")
		a.later(4 * time.Minute)
		Expect(a.vault.Step(a.ctx)).To(Succeed())
		Expect(a.result(asked)).To(MatchJSON(token))
	})

	It("refuses an envelope that would rebuild the key, and one that signs where the policy has none", func() {
		a := newApp(groups...)
		state := must(a.org.Admin.Sync(a.ctx))
		of := func(name string, version int) envelope.Header {
			return envelope.Header{Secret: name, Version: version, Policy: must(state.InForce[name].Body.Policy.Digest())}
		}
		members := func(name string) (list []envelope.Group) {
			for _, g := range state.InForce[name].Body.Policy.Spec.Groups {
				made := envelope.Group{Name: g.Name, Need: g.Need}
				for _, m := range g.Members {
					made.Members = append(made.Members, envelope.Member{Name: m, Key: state.Members["acme/"+m].ShareKey})
				}
				list = append(list, made)
			}
			return list
		}
		whole := must(envelope.Seal(of("app-key", 2), members("app-key"), a.pem()))
		split := must(envelope.SealKey(of("api-key", 2), members("api-key"), a.key))
		_, first := a.org.Admin.State(a.ctx, vault.KindEnvelope, []string{"acme"}, whole)
		_, second := a.org.Admin.State(a.ctx, vault.KindEnvelope, []string{"acme"}, split)
		for _, err := range []error{first, second} {
			if err != nil {
				Expect(err).To(MatchError(ContainSubstring("only a policy with threshold")))
			}
		}
		state = must(a.org.Admin.Sync(a.ctx))
		Expect(state.Envelopes["app-key"].Body.Version).To(Equal(1))
		Expect(state.Envelopes["api-key"].Body.Version).To(Equal(1))
	})

	It("takes only an RSA key", func() {
		a := newApp(groups...)
		_, err := client.Put(a.ctx, a.org.Admin, "app-key", []byte("a password"))
		Expect(err).To(MatchError(ContainSubstring("not a private key in PEM")))
	})
})
