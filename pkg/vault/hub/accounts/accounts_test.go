package accounts_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/accounts"
	"github.com/flanksource/telltale/pkg/vault/hub/remote"
	"github.com/flanksource/telltale/pkg/vault/hub/wire"
	"github.com/flanksource/telltale/pkg/vault/join"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

func TestAccounts(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Accounts of the hub's page")
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

func newKey() *rsa.PrivateKey {
	made, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return made
}

var clerks, another = newKey(), newKey()

// published are the public keys as Clerk has them.
func published(keys map[string]*rsa.PrivateKey) []byte {
	set := []map[string]string{}
	for id, key := range keys {
		set = append(set, map[string]string{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": id,
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())})
	}
	text, err := json.Marshal(map[string]any{"keys": set})
	if err != nil {
		panic(err)
	}
	return text
}

// publishable is a key as Clerk makes them, without the padding of base64.
func publishable(host string) string {
	return "pk_test_" + base64.RawStdEncoding.EncodeToString([]byte(host+"$"))
}

var page = fstest.MapFS{
	"hub.html":          {Data: []byte("<title>Telltale vault</title>")},
	"assets/hub-1.js":   {Data: []byte("start()")},
	"assets/deep/x.css": {Data: []byte("a{}")},
}

var _ = Describe("the hub's page and its accounts", func() {
	var (
		h       *hub.Hub
		server  *httptest.Server
		clerk   *httptest.Server
		down    atomic.Bool
		asked   atomic.Int32
		options accounts.Options
	)
	BeforeEach(func(ctx SpecContext) {
		down.Store(false)
		asked.Store(0)
		clerk = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			if down.Load() || r.URL.Path != "/.well-known/jwks.json" {
				http.Error(w, "down", http.StatusBadGateway)
				return
			}
			_, _ = w.Write(published(map[string]*rsa.PrivateKey{"one": clerks}))
		}))
		DeferCleanup(clerk.Close)
		mux := http.NewServeMux()
		server = httptest.NewServer(mux)
		DeferCleanup(server.Close)
		h = must(hub.New(ctx, hub.Options{Directory: GinkgoT().TempDir(), Key: keeper.NewLocal([32]byte{1}), Hosting: &hub.Hosting{URL: server.URL}, Client: &http.Client{Timeout: 10 * time.Second}}))
		DeferCleanup(h.Close)
		options = accounts.Options{
			Settings: accounts.Settings{SignUp: true, Issuer: clerk.URL, PublishableKey: publishable(strings.TrimPrefix(clerk.URL, "https://"))},
			URL:      server.URL, Page: page, Transport: clerk.Client().Transport,
		}
		mux.Handle("/", h)
		must(accounts.New(h, options)).Register(mux)
	})

	claims := func(account string, changes jwt.MapClaims) jwt.MapClaims {
		now := time.Now()
		all := jwt.MapClaims{"iss": clerk.URL, "sub": account, "sid": "sess_1", "azp": server.URL, "iat": now.Unix(), "nbf": now.Add(-10 * time.Second).Unix(), "exp": now.Add(time.Minute).Unix()}
		maps.Copy(all, changes)
		maps.DeleteFunc(all, func(_ string, value any) bool { return value == nil })
		return all
	}
	sign := func(method jwt.SigningMethod, key any, c jwt.MapClaims) string {
		GinkgoHelper()
		token := jwt.NewWithClaims(method, c)
		token.Header["kid"] = "one"
		return must(token.SignedString(key))
	}
	token := func(account string) string {
		GinkgoHelper()
		return sign(jwt.SigningMethodRS256, clerks, claims(account, nil))
	}
	type answer struct {
		Status int
		Header http.Header
		Body   string
	}
	ask := func(method, path, body string, headers ...string) answer {
		GinkgoHelper()
		r := must(http.NewRequest(method, server.URL+path, strings.NewReader(body)))
		for i := 0; i < len(headers); i += 2 {
			r.Header.Add(headers[i], headers[i+1])
		}
		got := must(http.DefaultClient.Do(r))
		defer func() { Expect(got.Body.Close()).To(Succeed()) }()
		return answer{got.StatusCode, got.Header, string(must(io.ReadAll(got.Body)))}
	}
	as := func(account, method, path, body string) answer {
		GinkgoHelper()
		return ask(method, path, body, "Authorization", "Bearer "+token(account))
	}
	vaults := func(account string) (list []wire.Vault) {
		GinkgoHelper()
		got := as(account, http.MethodGet, wire.Account+"/vaults", "")
		Expect(got.Status).To(Equal(http.StatusOK), got.Body)
		Expect(json.Unmarshal([]byte(got.Body), &list)).To(Succeed())
		return list
	}
	code := func(account, organization string) wire.Code {
		GinkgoHelper()
		got := as(account, http.MethodPost, wire.Account+"/codes", `{"organization":"`+organization+`","environment":"test"}`)
		Expect(got.Status).To(Equal(http.StatusOK), got.Body)
		var c wire.Code
		Expect(json.Unmarshal([]byte(got.Body), &c)).To(Succeed())
		return c
	}
	// begin is the phone, which gets nothing but the link. It gives the first entry's digest.
	begin := func(ctx context.Context, link string) string {
		GinkgoHelper()
		address, ticket, _ := strings.Cut(link, "/start#")
		claim := wire.Claim{Ticket: ticket, Claimant: rand.Text()}
		c := must(remote.Claim(ctx, http.DefaultClient, address, claim))
		key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
		genesis := vault.Genesis{Organization: c.Organization, Need: 1, Admins: []vault.Admin{{Name: "alice", Key: must(vault.Point(key.Public()))}}}
		o := must(client.Begin{Environment: c.Environment, Genesis: genesis, Key: c.Key, URL: c.URL, Now: time.Now()}.Make())
		Expect(remote.Begin(ctx, http.DefaultClient, address, wire.Begin{Claim: claim, Network: vault.Network{Organizations: []vault.Organization{*o}}})).To(Succeed())
		return o.Ledger.Genesis
	}

	It("goes from a name to a vault that its account confirms", func(ctx SpecContext) {
		Expect(vaults("user_1")).To(BeEmpty())
		c := code("user_1", "acme")
		Expect(c.Link).To(HavePrefix(server.URL + "/start#"))
		Expect(c.Seconds).To(BeNumerically("~", 600, 2))
		Expect(vaults("user_1")).To(HaveExactElements(And(HaveField("Organization", "acme"), HaveField("Environment", ledger.Test), HaveField("State", "reserved"), HaveField("Mark", ""))))

		genesis := begin(ctx, c.Link)
		Expect(vaults("user_1")).To(HaveExactElements(And(HaveField("State", "begun"), HaveField("Genesis", genesis), HaveField("Mark", join.Mark(genesis)))))
		Expect(as("user_1", http.MethodPost, wire.Account+"/confirm", `{"genesis":"`+genesis+`"}`).Status).To(Equal(http.StatusOK))
		Expect(vaults("user_1")).To(HaveExactElements(HaveField("State", "confirmed")))
		Expect(as("user_1", http.MethodPost, wire.Account+"/discard", `{"genesis":"`+genesis+`"}`)).To(And(HaveField("Status", http.StatusForbidden), HaveField("Body", ContainSubstring("only an administrator"))))
	})

	It("lets an account do nothing with the vault of another", func(ctx SpecContext) {
		genesis := begin(ctx, code("user_1", "acme").Link)
		Expect(vaults("user_2")).To(BeEmpty())
		for _, what := range []string{"/confirm", "/discard"} {
			Expect(as("user_2", http.MethodPost, wire.Account+what, `{"genesis":"`+genesis+`"}`)).To(And(HaveField("Status", http.StatusNotFound), HaveField("Body", ContainSubstring("no such vault"))))
		}
		Expect(as("user_2", http.MethodPost, wire.Account+"/codes", `{"organization":"acme","environment":"test"}`)).To(And(HaveField("Status", http.StatusConflict), HaveField("Body", ContainSubstring("acme is taken"))))
		Expect(vaults("user_1")).To(HaveExactElements(HaveField("State", "begun")))
		Expect(as("user_1", http.MethodPost, wire.Account+"/discard", `{"genesis":"`+genesis+`"}`).Status).To(Equal(http.StatusOK))
		Expect(vaults("user_1")).To(BeEmpty())
	})

	It("says why a name can't be had", func() {
		for body, status := range map[string]int{
			`{"organization":"Acme","environment":"test"}`:       http.StatusBadRequest,
			`{"organization":"acme","environment":"production"}`: http.StatusForbidden,
			`{"organization":"acme"}`:                            http.StatusForbidden,
			`{`:                                                  http.StatusBadRequest,
		} {
			Expect(as("user_1", http.MethodPost, wire.Account+"/codes", body).Status).To(Equal(status), body)
		}
	})

	DescribeTable("takes only a session of Clerk's for this page", func(make func() []string) {
		for _, one := range [][2]string{{http.MethodGet, "/vaults"}, {http.MethodPost, "/codes"}, {http.MethodPost, "/confirm"}, {http.MethodPost, "/discard"}} {
			got := ask(one[0], wire.Account+one[1], `{"organization":"acme","environment":"test"}`, make()...)
			Expect(got.Status).To(Equal(http.StatusUnauthorized), got.Body)
			Expect(got.Body).To(ContainSubstring("sign in again"))
		}
		Expect(vaults("user_1")).To(BeEmpty())
	},
		Entry("not nobody", func() []string { return nil }),
		Entry("not a cookie, which another site's request would bring too", func() []string {
			return []string{"Cookie", "__session=" + token("user_1") + "; __client_uat=1"}
		}),
		Entry("not another scheme", func() []string { return []string{"Authorization", "Basic " + token("user_1")} }),
		Entry("not two", func() []string {
			return []string{"Authorization", "Bearer " + token("user_1"), "Authorization", "Bearer " + token("user_2")}
		}),
		Entry("not of another issuer", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodRS256, clerks, claims("user_1", jwt.MapClaims{"iss": "https://clerk.elsewhere.example.com"}))}
		}),
		Entry("not one that is over", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodRS256, clerks, claims("user_1", jwt.MapClaims{"exp": time.Now().Add(-time.Minute).Unix()}))}
		}),
		Entry("not one without an end", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodRS256, clerks, claims("user_1", jwt.MapClaims{"exp": nil}))}
		}),
		Entry("not one for later", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodRS256, clerks, claims("user_1", jwt.MapClaims{"nbf": time.Now().Add(time.Minute).Unix()}))}
		}),
		Entry("not one that another key signed", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodRS256, another, claims("user_1", nil))}
		}),
		Entry("not one that nobody signed", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType, claims("user_1", nil))}
		}),
		Entry("not one that is signed with Clerk's public key as a password", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodHS256, clerks.N.Bytes(), claims("user_1", nil))}
		}),
		Entry("not one with another way to sign", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodRS512, clerks, claims("user_1", nil))}
		}),
		Entry("not one of another site of the same Clerk app", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodRS256, clerks, claims("user_1", jwt.MapClaims{"azp": "https://other.example.com"}))}
		}),
		Entry("not one that names no site", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodRS256, clerks, claims("user_1", jwt.MapClaims{"azp": nil}))}
		}),
		Entry("not one of an app that a person let in, which has no session", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodRS256, clerks, claims("user_1", jwt.MapClaims{"sid": nil}))}
		}),
		Entry("not nobody's", func() []string {
			return []string{"Authorization", "Bearer " + sign(jwt.SigningMethodRS256, clerks, claims("", nil))}
		}),
	)

	It("says that somebody has not finished to sign in, since signing in again would not help", func() {
		pending := "Bearer " + sign(jwt.SigningMethodRS256, clerks, claims("user_1", jwt.MapClaims{"sts": "pending"}))
		for _, one := range [][2]string{{http.MethodGet, "/vaults"}, {http.MethodPost, "/codes"}, {http.MethodPost, "/confirm"}, {http.MethodPost, "/discard"}} {
			got := ask(one[0], wire.Account+one[1], `{"organization":"acme","environment":"test"}`, "Authorization", pending)
			Expect(got.Status).To(Equal(http.StatusForbidden), got.Body)
			Expect(got.Body).To(ContainSubstring("isn't finished"))
		}
		Expect(vaults("user_1")).To(BeEmpty())
	})

	It("lets a registered iPhone install the app", func() {
		Expect(ask(http.MethodGet, "/app/manifest.plist", "").Status).To(Equal(http.StatusNotFound))
		options.App = &accounts.App{URL: "https://downloads.example.com/vault.ipa?a=1&b=2", Version: "0.1.1"}
		mux := http.NewServeMux()
		must(accounts.New(h, options)).Register(mux)
		get := func(path string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			return w
		}
		Expect(get(wire.Account).Body.String()).To(MatchJSON(`{"publishableKey":"` + options.PublishableKey + `","production":false,"app":{"url":"https://downloads.example.com/vault.ipa?a=1&b=2","version":"0.1.1"}}`))
		manifest := get("/app/manifest.plist")
		Expect(manifest.Code).To(Equal(http.StatusOK))
		Expect(manifest.Header().Get("Content-Type")).To(Equal("application/xml"))
		Expect(xml.Unmarshal(manifest.Body.Bytes(), new(struct{}))).To(Succeed())
		Expect(manifest.Body.String()).To(And(
			ContainSubstring("<string>https://downloads.example.com/vault.ipa?a=1&amp;b=2</string>"),
			ContainSubstring("<key>bundle-identifier</key><string>com.flanksource.telltale.vault</string>"),
			ContainSubstring("<key>bundle-version</key><string>0.1.1</string>")))
	})

	It("sends people to TestFlight, with or without a file", func() {
		options.App = &accounts.App{TestFlight: "https://testflight.apple.com/join/abc"}
		mux := http.NewServeMux()
		must(accounts.New(h, options)).Register(mux)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, wire.Account, nil))
		Expect(w.Body.String()).To(MatchJSON(`{"publishableKey":"` + options.PublishableKey + `","production":false,"app":{"testFlight":"https://testflight.apple.com/join/abc"}}`))
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/app/manifest.plist", nil))
		Expect(w.Code).To(Equal(http.StatusNotFound))
	})

	It("shows how to get the app without anything of Clerk's", func() {
		got := ask(http.MethodGet, "/app", "")
		Expect(got.Status).To(Equal(http.StatusOK))
		Expect(got.Header.Get("Content-Security-Policy")).To(HavePrefix("default-src 'none'; script-src 'self'; connect-src 'self';"))
	})

	It("says that it can't check anybody while Clerk's keys can't be read, and asks for them seldom", func() {
		down.Store(true)
		for range 5 {
			Expect(as("user_1", http.MethodGet, wire.Account+"/vaults", "").Status).To(Equal(http.StatusServiceUnavailable))
		}
		Expect(asked.Load()).To(Equal(int32(1)))
	})

	It("opens itself to no other site", func() {
		got := ask(http.MethodGet, wire.Account+"/vaults", "", "Authorization", "Bearer "+token("user_1"), "Origin", "https://other.example.com")
		Expect(got.Header).NotTo(HaveKey("Access-Control-Allow-Origin"))
		Expect(ask(http.MethodOptions, wire.Account+"/codes", "", "Origin", "https://other.example.com", "Access-Control-Request-Method", "POST").Header).NotTo(HaveKey("Access-Control-Allow-Origin"))
	})

	It("tells the page what it needs to begin, and nothing secret", func() {
		got := ask(http.MethodGet, wire.Account, "")
		Expect(got.Status).To(Equal(http.StatusOK))
		Expect(got.Body).To(MatchJSON(`{"publishableKey":"` + options.PublishableKey + `","production":false}`))
	})

	It("serves the page, which only its own scripts and Clerk's can run in", func() {
		for _, path := range []string{"/", "/sign-in"} {
			got := ask(http.MethodGet, path, "")
			Expect(got.Body).To(ContainSubstring("Telltale vault"))
			Expect(got.Header.Get("Cache-Control")).To(Equal("no-cache"))
			Expect(got.Header.Get("X-Content-Type-Options")).To(Equal("nosniff"))
			policy := got.Header.Get("Content-Security-Policy")
			Expect(policy).To(And(ContainSubstring("default-src 'none'"), ContainSubstring("frame-ancestors 'none'"), ContainSubstring("connect-src 'self' "+clerk.URL+" ")))
			Expect(policy).NotTo(ContainSubstring("unsafe-eval"))
			Expect(policy).To(MatchRegexp(`script-src 'self' https://challenges\.cloudflare\.com https://\*\.protect\.clerk\.com;`))
		}
		Expect(ask(http.MethodGet, "/assets/hub-1.js", "")).To(And(HaveField("Status", http.StatusOK), HaveField("Body", "start()")))
		Expect(ask(http.MethodGet, "/assets/", "").Status).To(Equal(http.StatusNotFound))
		Expect(ask(http.MethodGet, "/assets/deep/", "").Status).To(Equal(http.StatusNotFound))
		Expect(ask(http.MethodGet, "/other", "").Status).To(Equal(http.StatusNotFound))
	})

	It("lets the page of a code reach nobody, since the address has the code", func() {
		got := ask(http.MethodGet, "/start", "")
		Expect(got.Status).To(Equal(http.StatusOK))
		Expect(got.Header.Get("Content-Security-Policy")).To(Equal("default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'"))
		Expect(got.Header.Get("Referrer-Policy")).To(Equal("no-referrer"))
	})

	It("doesn't start without the page", func() {
		options.Page = fstest.MapFS{".gitkeep": {}}
		_, err := accounts.New(h, options)
		Expect(err).To(MatchError(ContainSubstring("built without its page")))
	})
})

var _ = DescribeTable("settings that cannot work", func(change func(*accounts.Settings), why string) {
	s := accounts.Settings{SignUp: true, Issuer: "https://clerk.acme.example.com", PublishableKey: publishable("clerk.acme.example.com")}
	Expect(len(s.PublishableKey[len("pk_test_"):])%4).NotTo(BeZero(), "as Clerk leaves out the padding")
	Expect(s.Validate()).To(Succeed())
	change(&s)
	err := s.Validate()
	Expect(err).To(MatchError(ContainSubstring(why)))
	Expect(err.Error()).NotTo(ContainSubstring("sk_test_"))
},
	Entry("no issuer", func(s *accounts.Settings) { s.Issuer = "" }, "issuer must be https"),
	Entry("an issuer without TLS", func(s *accounts.Settings) { s.Issuer = "http://clerk.example.com" }, "issuer must be https"),
	Entry("an issuer with a path", func(s *accounts.Settings) { s.Issuer += "/" }, "issuer must be https"),
	Entry("no key", func(s *accounts.Settings) { s.PublishableKey = "" }, "publishableKey"),
	Entry("Clerk's secret key", func(s *accounts.Settings) { s.PublishableKey = "sk_test_" + string(bytes.Repeat([]byte("a"), 40)) }, "secret key"),
	Entry("an app without TLS", func(s *accounts.Settings) { s.App = &accounts.App{URL: "http://example.com/vault.ipa", Version: "1"} }, "app.url must be https"),
	Entry("an app without a version", func(s *accounts.Settings) { s.App = &accounts.App{URL: "https://example.com/vault.ipa"} }, "app.version"),
	Entry("a TestFlight link of somebody else", func(s *accounts.Settings) { s.App = &accounts.App{TestFlight: "https://testflight.example.com/join/a"} }, "app.testFlight must be"),
	Entry("an app that is nowhere", func(s *accounts.Settings) { s.App = &accounts.App{} }, "app needs url or testFlight"),
	Entry("the key of another app", func(s *accounts.Settings) { s.PublishableKey = publishable("clerk.other.example.com") }, "is of clerk.other.example.com"),
)
