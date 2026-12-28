package signin_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	_ "modernc.org/sqlite"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
	"github.com/flanksource/telltale/pkg/proxy/signin"
)

func TestSignIn(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Sign-in")
}

const (
	address  = "https://mcp.example.com"
	claude   = "https://claude.ai/oauth/client.json"
	back     = "https://claude.ai/callback"
	verifier = "a-verifier-that-is-at-least-forty-three-characters-long"
)

var key = func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}()

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// google stands in for the provider: it gives an ID token for a code, holding
// it to what the browser was sent with.
type google struct {
	claims jwt.MapClaims
	asked  url.Values // what the browser came with
	forms  []url.Values
	status int
}

func (g *google) RoundTrip(r *http.Request) (*http.Response, error) {
	answer := httptest.NewRecorder()
	switch r.URL.String() {
	case signin.Google + "/.well-known/openid-configuration":
		_ = json.NewEncoder(answer).Encode(map[string]string{
			"issuer": signin.Google, "authorization_endpoint": signin.Google + "/o/oauth2/v2/auth",
			"token_endpoint": "https://oauth2.googleapis.com/token", "jwks_uri": "https://www.googleapis.com/oauth2/v3/certs",
		})
	case "https://www.googleapis.com/oauth2/v3/certs":
		_ = json.NewEncoder(answer).Encode(map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "kid": "k", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	case "https://oauth2.googleapis.com/token":
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		g.forms = append(g.forms, form)
		if g.status != 0 || challenge(form.Get("code_verifier")) != g.asked.Get("code_challenge") {
			answer.WriteHeader(max(g.status, http.StatusBadRequest))
			_, _ = answer.WriteString(`{"error": "invalid_grant", "error_description": "a secret detail"}`)
			break
		}
		claims := jwt.MapClaims{
			"iss": signin.Google, "aud": "the-client", "sub": "1234", "email": "ada@acme.com", "email_verified": true, "hd": "acme.com",
			"nonce": g.asked.Get("nonce"), "exp": time.Now().Add(time.Hour).Unix(),
		}
		for name, value := range g.claims {
			claims[name] = value
		}
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = "k"
		signed, err := token.SignedString(key)
		if err != nil {
			return nil, err
		}
		_ = json.NewEncoder(answer).Encode(map[string]string{"id_token": signed})
	default:
		return nil, errors.New("nothing is at " + r.URL.String())
	}
	return answer.Result(), nil
}

var _ = Describe("Signing in", func() {
	var (
		server   *signin.Server
		options  signin.Options
		provider *google
		database *sql.DB
		log      []signin.Entry
		now      time.Time
		permits  bool
		client   *oauth.Client
		cookies  map[string]*http.Cookie
	)

	BeforeEach(func() {
		var err error
		database, err = sql.Open("sqlite", "file:"+filepath.Join(GinkgoT().TempDir(), "db")+"?_pragma=busy_timeout(5000)")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(database.Close)
		_, err = database.Exec(signin.Schema)
		Expect(err).NotTo(HaveOccurred())
		provider, log, now, permits, cookies = &google{}, nil, time.Now(), true, map[string]*http.Cookie{}
		client = &oauth.Client{ID: claude, Name: "Claude", RedirectURIs: []string{back}, GrantTypes: []string{"authorization_code", "refresh_token"}}
		var logging sync.Mutex
		options = signin.Options{
			Address: address, Suffix: "/mcp", Purpose: "use its tools that the policies here allow you", Lifetime: 30 * 24 * time.Hour,
			Database: database, Now: func() time.Time { return now },
			Provider: signin.Provider{Name: "google", Issuer: signin.Google, ClientID: "the-client", Secret: "the-secret", Require: map[string]string{"hd": "acme.com"}, Documents: provider, Transport: provider},
			Client: func(_ context.Context, id string) (*oauth.Client, error) {
				if id != client.ID {
					return nil, errors.New("no such client")
				}
				return client, nil
			},
			Server:  func(_ context.Context, name string) (bool, error) { return name == "docs" || name == "wiki", nil },
			Permits: func(context.Context, *identity.Caller, string) (bool, error) { return permits, nil },
			Log:     func(entry signin.Entry) { logging.Lock(); defer logging.Unlock(); log = append(log, entry) },
		}
		server, err = signin.New(options)
		Expect(err).NotTo(HaveOccurred())
	})

	// do is a browser, or a client when it posts to /token.
	do := func(method, target string, form url.Values) *http.Response {
		GinkgoHelper()
		r := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		for _, c := range w.Result().Cookies() {
			if cookies[c.Name] = c; c.MaxAge < 0 {
				delete(cookies, c.Name)
			}
		}
		return w.Result()
	}
	text := func(r *http.Response) string {
		GinkgoHelper()
		body, err := io.ReadAll(r.Body)
		Expect(err).NotTo(HaveOccurred())
		return string(body)
	}
	location := func(r *http.Response) *url.URL {
		GinkgoHelper()
		to, err := r.Location()
		Expect(err).NotTo(HaveOccurred(), "%d %s", r.StatusCode, text(r))
		return to
	}
	request := func(changes ...string) url.Values {
		query := url.Values{
			"client_id": {claude}, "redirect_uri": {back}, "response_type": {"code"}, "state": {"their state"},
			"code_challenge": {challenge(verifier)}, "code_challenge_method": {"S256"}, "resource": {address + "/docs/mcp"},
		}
		for i := 0; i < len(changes); i += 2 {
			query.Set(changes[i], changes[i+1])
		}
		return query
	}
	hidden := regexp.MustCompile(`name="request" value="([^"]+)"`)
	// ask is the consent page, and the ID of the sign-in.
	ask := func(query url.Values) (page, id string) {
		GinkgoHelper()
		r := do(http.MethodGet, "/authorize?"+query.Encode(), nil)
		page = text(r)
		Expect(r.StatusCode).To(Equal(http.StatusOK), page)
		return page, hidden.FindStringSubmatch(page)[1]
	}
	// agree is where the provider sends the browser back to.
	agree := func(id string) string {
		GinkgoHelper()
		to := location(do(http.MethodPost, "/approve", url.Values{"request": {id}, "answer": {"continue"}}))
		Expect(to.Host).To(Equal("accounts.google.com"))
		provider.asked = to.Query()
		return "/callback?" + url.Values{"state": {provider.asked.Get("state")}, "code": {"googles-code"}}.Encode()
	}
	code := func(query url.Values) string {
		GinkgoHelper()
		_, id := ask(query)
		return location(do(http.MethodGet, agree(id), nil)).Query().Get("code")
	}
	exchange := func(form url.Values) (int, map[string]any) {
		GinkgoHelper()
		r := do(http.MethodPost, "/token", form)
		var answer map[string]any
		Expect(json.NewDecoder(r.Body).Decode(&answer)).To(Succeed())
		return r.StatusCode, answer
	}
	forCode := func(code string, changes ...string) url.Values {
		form := url.Values{"grant_type": {"authorization_code"}, "client_id": {claude}, "redirect_uri": {back}, "code": {code}, "code_verifier": {verifier}, "resource": {address + "/docs/mcp"}}
		for i := 0; i < len(changes); i += 2 {
			form.Set(changes[i], changes[i+1])
		}
		return form
	}
	forRefresh := func(token string) url.Values {
		return url.Values{"grant_type": {"refresh_token"}, "client_id": {claude}, "refresh_token": {token}}
	}
	tokens := func() (access, refresh string) {
		GinkgoHelper()
		status, answer := exchange(forCode(code(request())))
		Expect(status).To(Equal(http.StatusOK), "%v", answer)
		return answer["access_token"].(string), answer["refresh_token"].(string)
	}
	rows := func(table string) (count int) {
		GinkgoHelper()
		Expect(database.QueryRow("SELECT count(*) FROM " + table).Scan(&count)).To(Succeed())
		return count
	}

	It("gives a person's app a token for one server", func() {
		page, id := ask(request())
		Expect(page).To(And(ContainSubstring("Let Claude use docs as you?"), ContainSubstring(claude), ContainSubstring("<dd>claude.ai</dd>"), ContainSubstring("Continue with Google"),
			ContainSubstring("It will be able to use its tools that the policies here allow you, for up to 30 days.")))

		callback := agree(id)
		Expect(provider.asked).To(MatchKeys(IgnoreExtras, Keys{
			"client_id": ConsistOf("the-client"), "redirect_uri": ConsistOf(address + "/callback"), "scope": ConsistOf("openid email profile"),
			"hd": ConsistOf("acme.com"), "prompt": ConsistOf("select_account"), "code_challenge_method": ConsistOf("S256"),
		}))
		to := location(do(http.MethodGet, callback, nil))
		Expect(to.Scheme + "://" + to.Host + to.Path).To(Equal(back))
		Expect(to.Query()).To(MatchAllKeys(Keys{"code": HaveLen(1), "state": ConsistOf("their state"), "iss": ConsistOf(address)}))
		Expect(provider.forms).To(ConsistOf(MatchKeys(IgnoreExtras, Keys{"code": ConsistOf("googles-code"), "client_secret": ConsistOf("the-secret")})))
		Expect(cookies).To(BeEmpty())

		status, answer := exchange(forCode(to.Query().Get("code")))
		Expect(status).To(Equal(http.StatusOK))
		Expect(answer).To(MatchAllKeys(Keys{"access_token": HavePrefix("telltale_access_"), "refresh_token": HavePrefix("telltale_refresh_"), "token_type": Equal("Bearer"), "expires_in": BeEquivalentTo(900)}))

		access := answer["access_token"].(string)
		Expect(signin.Issued(access)).To(BeTrue())
		caller, err := server.Caller(context.Background(), access, "docs")
		Expect(err).NotTo(HaveOccurred())
		Expect(*caller).To(MatchFields(IgnoreExtras, Fields{
			"Provider": Equal("google"), "Subject": Equal("1234"), "Client": Equal(claude),
			"Claims": Equal(jwt.MapClaims{"sub": "1234", "email": "ada@acme.com", "email_verified": true, "hd": "acme.com"}),
		}))
		_, err = server.Caller(context.Background(), access, "wiki")
		Expect(err).To(MatchError(ContainSubstring("another server")))
		Expect(log).To(ConsistOf(signin.Entry{Event: "sign-in", Caller: map[string]string{"issuer": "google", "sub": "1234", "email": "ada@acme.com"}, Client: claude, Server: "docs", Allow: true}))
	})

	It("serves something other than MCP servers, for as long as it says", func() {
		options.Suffix, options.Purpose, options.Lifetime = "", "ask for access as you", 12*time.Hour
		options.Server = func(_ context.Context, name string) (bool, error) { return name == "access", nil }
		var err error
		server, err = signin.New(options)
		Expect(err).NotTo(HaveOccurred())
		at := address + "/access"
		page, id := ask(request("resource", at))
		Expect(page).To(ContainSubstring("It will be able to ask for access as you, for up to 12 hours."))
		got := location(do(http.MethodGet, agree(id), nil)).Query().Get("code")
		status, answer := exchange(forCode(got, "resource", at))
		Expect(status).To(Equal(http.StatusOK), "%v", answer)
		caller, err := server.Caller(context.Background(), answer["access_token"].(string), "access")
		Expect(err).NotTo(HaveOccurred())
		Expect(caller.Subject).To(Equal("1234"))
		Expect(server.Challenge("access")).To(ContainSubstring(`/.well-known/oauth-protected-resource/access"`))
		Expect(do(http.MethodGet, "/.well-known/oauth-protected-resource/access", nil).StatusCode).To(Equal(http.StatusOK))
		Expect(do(http.MethodGet, "/.well-known/oauth-protected-resource/access/mcp", nil).StatusCode).To(Equal(http.StatusNotFound))

		now = now.Add(12*time.Hour + time.Second)
		status, _ = exchange(forRefresh(answer["refresh_token"].(string)))
		Expect(status).To(Equal(http.StatusBadRequest))
	})

	Describe("with groups to look up", func() {
		var groups []string
		var problem error

		BeforeEach(func() {
			groups, problem = []string{"Engineering@acme.com"}, nil
			provider.claims = jwt.MapClaims{"groups": []string{"made-up@acme.com"}}
			options.Groups = func(context.Context, *identity.Caller) ([]string, error) { return groups, problem }
			options.Permits = func(_ context.Context, caller *identity.Caller, _ string) (bool, error) {
				Expect(caller.Claims["groups"]).To(Equal([]any{"engineering@acme.com"}))
				return true, nil
			}
			var err error
			server, err = signin.New(options)
			Expect(err).NotTo(HaveOccurred())
		})

		It("knows those of the moment, and keeps none", func() {
			access, _ := tokens()
			var kept string
			Expect(database.QueryRow("SELECT claims FROM grants").Scan(&kept)).To(Succeed())
			Expect(kept).NotTo(ContainSubstring("groups"))
			groups = nil
			caller, err := server.Caller(context.Background(), access, "docs")
			Expect(err).NotTo(HaveOccurred())
			Expect(caller.Claims["groups"]).To(BeEmpty())
		})

		It("lets nobody through when they cannot be looked up", func() {
			access, _ := tokens()
			problem = errors.New("google is down")
			_, err := server.Caller(context.Background(), access, "docs")
			Expect(err).To(MatchError(problem))
			_, id := ask(request())
			Expect(do(http.MethodGet, agree(id), nil).StatusCode).To(Equal(http.StatusBadGateway))
			Expect(rows("grants")).To(Equal(1))
		})
	})

	It("keeps no secret", func() {
		access, refresh := tokens()
		var kept string
		Expect(database.QueryRow(`SELECT (SELECT group_concat(hash || grant_id) FROM tokens) || (SELECT group_concat(id || claims) FROM grants)`).Scan(&kept)).To(Succeed())
		for _, secret := range []string{access, refresh, "the-secret", "googles-code"} {
			Expect(kept).NotTo(ContainSubstring(secret))
		}
		Expect(rows("sign_ins")).To(BeZero())
	})

	Describe("a request", func() {
		It("is not sent on to an address that is not the client's", func() {
			for _, changes := range [][]string{{"redirect_uri", "https://evil.example.com/"}, {"redirect_uri", ""}, {"redirect_uri", back + "/x"}, {"client_id", "https://evil.example.com/c.json"}} {
				r := do(http.MethodGet, "/authorize?"+request(changes...).Encode(), nil)
				Expect(r.StatusCode).To(Equal(http.StatusBadRequest))
				Expect(r.Header).NotTo(HaveKey("Location"))
			}
		})

		DescribeTable("that is wrong is refused here, and leads nowhere", func(name, value, problem string) {
			r := do(http.MethodGet, "/authorize?"+request(name, value).Encode(), nil)
			Expect(r.StatusCode).To(Equal(http.StatusBadRequest))
			Expect(r.Header).NotTo(HaveKey("Location"))
			page := text(r)
			Expect(page).To(ContainSubstring(problem))
			Expect(page).NotTo(ContainSubstring(back))
			Expect(rows("sign_ins")).To(BeZero())
			Expect(log).To(ConsistOf(MatchFields(IgnoreExtras, Fields{"Client": Equal(claude), "Allow": BeFalse()})))
		},
			Entry("without PKCE", "code_challenge", "", "PKCE with S256 is required"),
			Entry("with a challenge that is no hash", "code_challenge", "plain", "PKCE with S256 is required"),
			Entry("with plain PKCE", "code_challenge_method", "plain", "PKCE with S256 is required"),
			Entry("for a token at once", "response_type", "token", "response_type must be code"),
			Entry("for no server", "resource", "", "resource must be the address"),
			Entry("for the gateway as a whole", "resource", address, "resource must be the address"),
			Entry("for an unknown server", "resource", address+"/other/mcp", "resource must be the address"),
			Entry("for another gateway", "resource", "https://evil.example.com/docs/mcp", "resource must be the address"),
			Entry("with a state too long", "state", strings.Repeat("x", 3000), "state is too long"),
		)

		It("cannot say anything twice", func() {
			r := do(http.MethodGet, "/authorize?"+request().Encode()+"&resource="+url.QueryEscape(address+"/wiki/mcp"), nil)
			Expect(r.StatusCode).To(Equal(http.StatusBadRequest))
		})

		It("cannot write the page", func() {
			client.Name = `<script>alert(1)</script>`
			page, _ := ask(request())
			Expect(page).NotTo(ContainSubstring("<script>"))
			r := do(http.MethodGet, "/authorize?"+request().Encode(), nil)
			Expect(r.Header.Get("Content-Security-Policy")).To(And(ContainSubstring("default-src 'none'"), ContainSubstring("frame-ancestors 'none'")))
			Expect(r.Header.Get("Cache-Control")).To(Equal("no-store"))
		})
	})

	Describe("the person", func() {
		It("can decline", func() {
			_, id := ask(request())
			to := location(do(http.MethodPost, "/approve", url.Values{"request": {id}, "answer": {"cancel"}}))
			Expect(to.Query()).To(MatchKeys(IgnoreExtras, Keys{"error": ConsistOf("access_denied"), "state": ConsistOf("their state")}))
			Expect(do(http.MethodPost, "/approve", url.Values{"request": {id}, "answer": {"continue"}}).StatusCode).To(Equal(http.StatusBadRequest))
		})

		It("must be the one who started", func() {
			_, id := ask(request())
			callback := agree(id)
			cookies = map[string]*http.Cookie{}
			Expect(do(http.MethodPost, "/approve", url.Values{"request": {id}, "answer": {"continue"}}).StatusCode).To(Equal(http.StatusBadRequest))
			Expect(do(http.MethodGet, callback, nil).StatusCode).To(Equal(http.StatusBadRequest))
			Expect(provider.forms).To(BeEmpty())
		})

		It("must agree before anything comes back", func() {
			_, id := ask(request())
			Expect(do(http.MethodGet, "/callback?code=x&state="+url.QueryEscape(id), nil).StatusCode).To(Equal(http.StatusBadRequest))
			Expect(provider.forms).To(BeEmpty())
		})

		It("comes back once", func() {
			_, id := ask(request())
			callback := agree(id)
			kept := map[string]*http.Cookie{}
			for name, c := range cookies {
				kept[name] = c
			}
			location(do(http.MethodGet, callback, nil))
			cookies = kept
			Expect(do(http.MethodGet, callback, nil).StatusCode).To(Equal(http.StatusBadRequest))
			Expect(provider.forms).To(HaveLen(1))
		})

		It("has ten minutes", func() {
			_, id := ask(request())
			callback := agree(id)
			now = now.Add(11 * time.Minute)
			Expect(do(http.MethodGet, callback, nil).StatusCode).To(Equal(http.StatusBadRequest))
		})

		It("is told when no policy lets them in", func() {
			permits = false
			_, id := ask(request())
			r := do(http.MethodGet, agree(id), nil)
			Expect(r.StatusCode).To(Equal(http.StatusForbidden))
			Expect(text(r)).To(ContainSubstring("You are signed in as ada@acme.com, but no policy lets you use docs"))
			Expect(rows("grants")).To(BeZero())
			Expect(log).To(ConsistOf(MatchFields(IgnoreExtras, Fields{"Allow": BeFalse(), "Reason": Equal("no policy permits it")})))
		})
	})

	DescribeTable("a token of the provider's must be right", func(name string, value any) {
		provider.claims = jwt.MapClaims{name: value}
		_, id := ask(request())
		r := do(http.MethodGet, agree(id), nil)
		Expect(r.StatusCode).To(Equal(http.StatusForbidden))
		Expect(rows("grants")).To(BeZero())
	},
		Entry("in who it is for", "aud", "another-client"),
		Entry("in who it is from", "iss", "https://evil.example.com"),
		Entry("in its company", "hd", "evil.com"),
		Entry("in having a company", "hd", nil),
		Entry("in its sign-in", "nonce", "another"),
		Entry("in its time", "exp", time.Now().Add(-time.Hour).Unix()),
	)

	It("keeps what a provider's refusal says out of its log and page", func() {
		provider.status = http.StatusBadRequest
		_, id := ask(request())
		r := do(http.MethodGet, agree(id), nil)
		Expect(r.StatusCode).To(Equal(http.StatusForbidden))
		Expect(text(r)).NotTo(ContainSubstring("invalid_grant"))
		Expect(log).To(ConsistOf(MatchFields(IgnoreExtras, Fields{"Reason": And(ContainSubstring("invalid_grant"), Not(ContainSubstring("secret")))})))
	})

	Describe("a code", func() {
		DescribeTable("is for who asked for it", func(name, value, problem string) {
			status, answer := exchange(forCode(code(request()), name, value))
			Expect(status).To(Equal(http.StatusBadRequest))
			Expect(answer).To(HaveKeyWithValue("error", problem))
			Expect(answer).NotTo(HaveKey("access_token"))
		},
			Entry("by client", "client_id", "https://evil.example.com/c.json", "invalid_grant"),
			Entry("by verifier", "code_verifier", "wrong", "invalid_grant"),
			Entry("by address", "redirect_uri", "https://claude.ai/other", "invalid_grant"),
			Entry("by server", "resource", address+"/wiki/mcp", "invalid_target"),
			Entry("by value", "code", "wrong", "invalid_grant"),
			Entry("by kind", "grant_type", "password", "unsupported_grant_type"),
			Entry("by a kind that nobody here answers", "grant_type", oauth.GrantTypeExchange, "unsupported_grant_type"),
		)

		It("leaves the token of another issuer to whoever answers for it", func() {
			var asked url.Values
			options.Exchange = func(w http.ResponseWriter, r *http.Request) { asked = r.PostForm; w.WriteHeader(http.StatusTeapot) }
			var err error
			server, err = signin.New(options)
			Expect(err).NotTo(HaveOccurred())
			form := url.Values{"grant_type": {oauth.GrantTypeExchange}, "audience": {"dns"}}
			Expect(do(http.MethodPost, "/token", form).StatusCode).To(Equal(http.StatusTeapot))
			Expect(asked).To(Equal(form))
			Expect(text(do(http.MethodGet, "/.well-known/oauth-authorization-server", nil))).To(ContainSubstring(oauth.GrantTypeExchange))
		})

		It("lasts a minute", func() {
			got := code(request())
			now = now.Add(61 * time.Second)
			status, _ := exchange(forCode(got))
			Expect(status).To(Equal(http.StatusBadRequest))
		})

		It("ends the grant when it is used twice", func() {
			got := code(request())
			_, answer := exchange(forCode(got))
			status, _ := exchange(forCode(got))
			Expect(status).To(Equal(http.StatusBadRequest))
			_, err := server.Caller(context.Background(), answer["access_token"].(string), "docs")
			Expect(err).To(HaveOccurred())
		})

		It("works for one of many at once", func() {
			got := code(request())
			var wait sync.WaitGroup
			var counting sync.Mutex
			worked := 0
			for range 8 {
				wait.Go(func() {
					defer GinkgoRecover()
					r := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader(forCode(got).Encode()))
					r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					w := httptest.NewRecorder()
					server.ServeHTTP(w, r)
					counting.Lock()
					defer counting.Unlock()
					if w.Code == http.StatusOK {
						worked++
					}
				})
			}
			wait.Wait()
			Expect(worked).To(BeNumerically("<=", 1))
			Expect(rows("grants")).To(BeZero())
		})
	})

	Describe("a refresh token", func() {
		It("is changed for a new one each time", func() {
			_, first := tokens()
			now = now.Add(time.Hour)
			status, answer := exchange(forRefresh(first))
			Expect(status).To(Equal(http.StatusOK))
			second := answer["refresh_token"].(string)
			Expect(second).NotTo(Equal(first))
			_, err := server.Caller(context.Background(), answer["access_token"].(string), "docs")
			Expect(err).NotTo(HaveOccurred())

			By("ending it all when an old one comes back")
			status, _ = exchange(forRefresh(first))
			Expect(status).To(Equal(http.StatusBadRequest))
			status, _ = exchange(forRefresh(second))
			Expect(status).To(Equal(http.StatusBadRequest))
			_, err = server.Caller(context.Background(), answer["access_token"].(string), "docs")
			Expect(err).To(HaveOccurred())
		})

		It("does not outlive the sign-in", func() {
			_, refresh := tokens()
			now = now.Add(30*24*time.Hour - time.Minute)
			status, answer := exchange(forRefresh(refresh))
			Expect(status).To(Equal(http.StatusOK))
			Expect(answer["expires_in"]).To(BeNumerically("<=", 60))
			now = now.Add(2 * time.Minute)
			status, _ = exchange(forRefresh(answer["refresh_token"].(string)))
			Expect(status).To(Equal(http.StatusBadRequest))
		})

		It("is not given to a client that does not use them", func() {
			client.GrantTypes = []string{"authorization_code"}
			_, answer := exchange(forCode(code(request())))
			Expect(answer).To(And(HaveKey("access_token"), Not(HaveKey("refresh_token"))))
		})
	})

	Describe("with tokens bound to a device's key", func() {
		device, other := challenge("the device's key"), challenge("another key")
		// proof is the key that a request to /token has a proof from.
		var proof string
		bound := func(changes ...string) url.Values {
			return request(append([]string{"dpop_jkt", device}, changes...)...)
		}

		BeforeEach(func() {
			proof = device
			options.Proof = func(*http.Request) (string, error) {
				if proof == "" {
					return "", errors.New("there is no proof")
				}
				return proof, nil
			}
			var err error
			server, err = signin.New(options)
			Expect(err).NotTo(HaveOccurred())
		})

		It("gives tokens for that key, and says which it is", func() {
			status, answer := exchange(forCode(code(bound())))
			Expect(status).To(Equal(http.StatusOK), "%v", answer)
			Expect(answer).To(HaveKeyWithValue("token_type", "DPoP"))
			status, answer = exchange(forRefresh(answer["refresh_token"].(string)))
			Expect(status).To(Equal(http.StatusOK), "%v", answer)
			caller, err := server.Caller(context.Background(), answer["access_token"].(string), "docs")
			Expect(err).NotTo(HaveOccurred())
			Expect(caller.Key).To(Equal(device))
			Expect(text(do(http.MethodGet, "/.well-known/oauth-authorization-server", nil))).To(ContainSubstring(`"dpop_signing_alg_values_supported":["ES256"]`))
		})

		DescribeTable("does not start for a key that is not named", func(key string) {
			r := do(http.MethodGet, "/authorize?"+bound("dpop_jkt", key).Encode(), nil)
			Expect(r.StatusCode).To(Equal(http.StatusBadRequest))
			Expect(text(r)).To(ContainSubstring("dpop_jkt must be"))
			Expect(rows("sign_ins")).To(BeZero())
		}, Entry("at all", ""), Entry("as a thumbprint", "abc"))

		It("gives whoever has a code or a refresh token nothing without the key, and ends nothing", func() {
			got := code(bound())
			for _, wrong := range []string{"", other} {
				proof = wrong
				status, answer := exchange(forCode(got))
				Expect(status).To(Equal(http.StatusBadRequest))
				Expect(answer).To(HaveKeyWithValue("error", "invalid_dpop_proof"))
			}
			proof = device
			_, answer := exchange(forCode(got))
			refresh := answer["refresh_token"].(string)
			_, next := exchange(forRefresh(refresh))
			proof = other
			status, answer := exchange(forRefresh(refresh)) // used, which would end the grant
			Expect(status).To(Equal(http.StatusBadRequest))
			Expect(answer).To(HaveKeyWithValue("error", "invalid_dpop_proof"))
			proof = device
			status, _ = exchange(forRefresh(next["refresh_token"].(string)))
			Expect(status).To(Equal(http.StatusOK))
		})

		It("knows no token whose key is gone", func() {
			_, answer := exchange(forCode(code(bound())))
			_, err := database.Exec("DELETE FROM device_keys")
			Expect(err).NotTo(HaveOccurred())
			_, err = server.Caller(context.Background(), answer["access_token"].(string), "docs")
			Expect(err).To(HaveOccurred())
			status, _ := exchange(forRefresh(answer["refresh_token"].(string)))
			Expect(status).To(Equal(http.StatusBadRequest))
		})

		It("sweeps the keys too, and needs their table", func() {
			_, answer := exchange(forCode(code(bound())))
			Expect(answer).To(HaveKey("access_token"))
			now = now.Add(31 * 24 * time.Hour)
			ask(bound())
			Expect(rows("device_keys")).To(Equal(1))
			Expect(server.Ready(context.Background())).To(Succeed())
			_, err := database.Exec("DROP TABLE device_keys")
			Expect(err).NotTo(HaveOccurred())
			Expect(server.Ready(context.Background())).To(MatchError(ContainSubstring("tables")))
		})
	})

	It("needs no table for keys when it binds nothing", func() {
		_, err := database.Exec("DROP TABLE device_keys")
		Expect(err).NotTo(HaveOccurred())
		access, refresh := tokens()
		caller, err := server.Caller(context.Background(), access, "docs")
		Expect(err).NotTo(HaveOccurred())
		Expect(caller.Key).To(BeEmpty())
		status, answer := exchange(forRefresh(refresh))
		Expect(status).To(Equal(http.StatusOK))
		Expect(answer).To(HaveKeyWithValue("token_type", "Bearer"))
		now = now.Add(31 * 24 * time.Hour)
		ask(request())
		Expect(server.Ready(context.Background())).To(Succeed())
	})

	It("knows no token but an access token that is still good", func() {
		access, refresh := tokens()
		for _, token := range []string{"", refresh, access + "x", "telltale_access_x"} {
			_, err := server.Caller(context.Background(), token, "docs")
			Expect(err).To(HaveOccurred())
		}
		now = now.Add(16 * time.Minute)
		_, err := server.Caller(context.Background(), access, "docs")
		Expect(err).To(MatchError(ContainSubstring("expired")))
	})

	It("ends a grant as soon as its row is deleted", func() {
		access, refresh := tokens()
		_, err := database.Exec(`DELETE FROM grants WHERE json_extract(claims, '$.email') = 'ada@acme.com'`)
		Expect(err).NotTo(HaveOccurred())
		_, err = server.Caller(context.Background(), access, "docs")
		Expect(err).To(HaveOccurred())
		status, _ := exchange(forRefresh(refresh))
		Expect(status).To(Equal(http.StatusBadRequest))
	})

	It("sweeps what has expired", func() {
		tokens()
		now = now.Add(31 * 24 * time.Hour)
		ask(request())
		Expect([]int{rows("sign_ins"), rows("grants"), rows("tokens")}).To(Equal([]int{1, 0, 0}))
	})

	It("tells a client where everything is", func() {
		Expect(server.Challenge("docs")).To(ContainSubstring(`resource_metadata="` + address + `/.well-known/oauth-protected-resource/docs/mcp"`))
		r := do(http.MethodGet, "/.well-known/oauth-protected-resource/docs/mcp", nil)
		Expect(r.Header.Get("Access-Control-Allow-Origin")).To(Equal("*"))
		Expect(text(r)).To(And(ContainSubstring(`"resource":"`+address+`/docs/mcp"`), ContainSubstring(`"authorization_servers":["`+address+`"]`)))
		Expect(do(http.MethodGet, "/.well-known/oauth-protected-resource/other/mcp", nil).StatusCode).To(Equal(http.StatusNotFound))
		metadata := text(do(http.MethodGet, "/.well-known/oauth-authorization-server", nil))
		Expect(metadata).To(And(ContainSubstring(`"issuer":"`+address+`"`), ContainSubstring(`"client_id_metadata_document_supported":true`), Not(ContainSubstring("registration_endpoint"))))
		Expect(do(http.MethodGet, "/authorize?"+request().Encode(), nil).Header).NotTo(HaveKey("Access-Control-Allow-Origin"))
	})

	It("leaves an exchange to whoever has one, says so, and otherwise knows no such thing", func() {
		form := url.Values{"grant_type": {oauth.GrantTypeExchange}, "subject_token": {"x"}}
		status, answer := exchange(form)
		Expect(status).To(Equal(http.StatusBadRequest))
		Expect(answer).To(Equal(map[string]any{"error": "unsupported_grant_type", "error_description": "grant_type must be one of authorization_code, refresh_token"}))
		Expect(text(do(http.MethodGet, "/.well-known/oauth-authorization-server", nil))).To(ContainSubstring(`"grant_types_supported":["authorization_code","refresh_token"]`))

		var got url.Values
		options.Exchange = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.PostForm
			_, _ = w.Write([]byte(`{}`))
		})
		// It has no device to prove.
		options.Proof = func(*http.Request) (string, error) { return "", errors.New("there is none") }
		var err error
		server, err = signin.New(options)
		Expect(err).NotTo(HaveOccurred())
		status, _ = exchange(form)
		Expect(status).To(Equal(200))
		Expect(got).To(Equal(form))
		Expect(text(do(http.MethodGet, "/.well-known/oauth-authorization-server", nil))).To(ContainSubstring(`"grant_types_supported":["authorization_code","refresh_token","urn:ietf:params:oauth:grant-type:token-exchange"]`))

		got = nil
		status, answer = exchange(url.Values{"grant_type": {oauth.GrantTypeExchange}, "audience": {"role:a", "role:b"}})
		Expect(status).To(Equal(http.StatusBadRequest))
		Expect(answer).To(HaveKeyWithValue("error", "invalid_request"))
		Expect(got).To(BeNil())
	})

	It("is ready once its tables and provider are there", func() {
		Expect(server.Ready(context.Background())).To(Succeed())
		_, err := database.Exec("DROP TABLE tokens")
		Expect(err).NotTo(HaveOccurred())
		Expect(server.Ready(context.Background())).To(MatchError(ContainSubstring("tables")))
	})

	It("asks for the provider's client only to sign somebody in", func() {
		id, secret, unreachable := "the-client", "the-secret", error(nil)
		asked := 0
		options.Provider.ClientID, options.Provider.Secret = "", ""
		options.Provider.Client = func(context.Context) (string, string, error) { asked++; return id, secret, unreachable }
		var err error
		server, err = signin.New(options)
		Expect(err).NotTo(HaveOccurred())
		Expect(do(http.MethodGet, "/.well-known/oauth-authorization-server", nil).StatusCode).To(Equal(http.StatusOK))
		Expect(asked).To(BeZero())
		Expect(do(http.MethodGet, "/authorize?"+request().Encode(), nil).StatusCode).To(Equal(http.StatusOK))
		Expect(server.Ready(context.Background())).To(Succeed())

		unreachable = errors.New("the vault is closed")
		Expect(do(http.MethodGet, "/authorize?"+request().Encode(), nil).StatusCode).To(BeNumerically(">=", 500))
		Expect(server.Ready(context.Background())).To(MatchError(ContainSubstring("the vault is closed")))
		Expect(do(http.MethodPost, "/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"x"}, "client_id": {claude}}).StatusCode).To(Equal(http.StatusBadRequest))
		unreachable, secret = nil, ""
		Expect(server.Ready(context.Background())).To(MatchError(ContainSubstring("no ID or secret")))
	})

	DescribeTable("does not start with options that are wrong", func(change func(*signin.Options)) {
		change(&options)
		_, err := signin.New(options)
		Expect(err).To(HaveOccurred())
	},
		Entry("http", func(o *signin.Options) { o.Address = "http://mcp.example.com" }),
		Entry("a path", func(o *signin.Options) { o.Address += "/x" }),
		Entry("a slash", func(o *signin.Options) { o.Address += "/" }),
		Entry("no secret", func(o *signin.Options) { o.Provider.Secret = "" }),
		Entry("no provider", func(o *signin.Options) { o.Provider.Issuer = "" }),
		Entry("no database", func(o *signin.Options) { o.Database = nil }),
		Entry("no purpose", func(o *signin.Options) { o.Purpose = "" }),
		Entry("no lifetime", func(o *signin.Options) { o.Lifetime = 0 }),
		Entry("a lifetime of part of an hour", func(o *signin.Options) { o.Lifetime = 90 * time.Minute }),
		Entry("a suffix that is no path", func(o *signin.Options) { o.Suffix = "mcp" }),
	)
})
