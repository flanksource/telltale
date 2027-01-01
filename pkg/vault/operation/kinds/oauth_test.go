package kinds_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/operation/oauth"
)

var _ = Describe("an OAuth login", func() {
	var (
		server *httptest.Server
		forms  []url.Values
		basic  string
		status int
		answer string
		now    time.Time
		kept   []string
		login  *oauth.Operation
	)
	BeforeEach(func() {
		forms, basic, kept, status, now, login = nil, "", nil, http.StatusOK, time.Now(), &oauth.Operation{}
		answer = `{"access_token":"access","token_type":"bearer","expires_in":3600}`
		server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			forms = append(forms, r.PostForm)
			if id, secret, ok := r.BasicAuth(); ok {
				basic = id + ":" + secret
			}
			if status == http.StatusFound {
				w.Header().Set("Location", "https://elsewhere.example/")
			}
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, answer)
		}))
		DeferCleanup(server.Close)
	})
	issue := func(secret string) (*operation.Token, error) {
		given, err := operation.Do(context.Background(), login, operation.Use{
			Secret: []byte(secret), HTTP: server.Client(), Now: func() time.Time { return now },
			Replace: func(secret []byte) error { kept = append(kept, string(secret)); return nil },
		})
		if err != nil {
			return nil, err
		}
		return given.(*operation.Token), nil
	}
	stored := func(more string) string {
		return fmt.Sprintf(`{"tokenUrl":%q,"refreshToken":"refresh",%s}`, server.URL, more)
	}

	It("asks for the scopes and the resource of the login, as its client", func() {
		token, err := issue(stored(`"client":{"id":"hub","secret":"s3cret"},"scopes":["mail.read","openid"],"resource":"https://mcp.example/"`))
		Expect(err).NotTo(HaveOccurred())
		Expect(token).To(Equal(&operation.Token{Token: "access", ExpiresAt: now.Add(time.Hour).Truncate(time.Second)}))
		Expect(forms).To(Equal([]url.Values{{
			"grant_type": {"refresh_token"}, "refresh_token": {"refresh"}, "client_id": {"hub"}, "client_secret": {"s3cret"},
			"scope": {"mail.read openid"}, "resource": {"https://mcp.example/"},
		}}))
		Expect(kept).To(BeEmpty())
	})

	It("can name its client in a header", func() {
		_, err := issue(stored(`"client":{"id":"hub","secret":"a b","basic":true}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(basic).To(Equal("hub:a+b"))
		Expect(forms[0]).NotTo(Or(HaveKey("client_id"), HaveKey("client_secret")))
	})

	It("gives everybody one token until shortly before it ends, or the login changes", func() {
		secret := stored(`"client":{"id":"hub"}`)
		for _, step := range []struct {
			after time.Duration
			asked int
		}{{0, 1}, {54 * time.Minute, 1}, {2 * time.Minute, 2}} {
			now = now.Add(step.after)
			_, err := issue(secret)
			Expect(err).NotTo(HaveOccurred())
			Expect(forms).To(HaveLen(step.asked))
		}
		_, err := issue(stored(`"client":{"id":"another"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(forms).To(HaveLen(3))
	})

	It("keeps what else a login has when its refresh token is replaced", func() {
		answer = `{"access_token":"access","token_type":"Bearer","expires_in":60,"refresh_token":"next"}`
		_, err := issue(stored(`"client":{"id":"hub","secret":"s3cret","basic":true},"scopes":["a"],"resource":"https://mcp.example/"`))
		Expect(err).NotTo(HaveOccurred())
		Expect(kept).To(HaveExactElements(MatchJSON(fmt.Sprintf(`{"tokenUrl":%q,"refreshToken":"next","client":{"id":"hub","secret":"s3cret","basic":true},"scopes":["a"],"resource":"https://mcp.example/"}`, server.URL))))
		_, err = issue(kept[0])
		Expect(err).NotTo(HaveOccurred())
		Expect(forms).To(HaveLen(1))
	})

	DescribeTable("says what is wrong, and never repeats the service's words", func(code int, text, why string) {
		status, answer = code, text
		_, err := issue(stored(`"client":{"id":"hub"}`))
		Expect(err).To(MatchError(ContainSubstring(why)))
		Expect(err.Error()).NotTo(ContainSubstring("refresh-me"))
	},
		Entry("an ended login", 400, `{"error":"invalid_grant","error_description":"refresh-me"}`, "sign in again"),
		Entry("a client that is gone", 401, `{"error":"invalid_client"}`, "sign in again"),
		Entry("a refusal with status 200", 200, `{"error":"invalid_grant"}`, "sign in again"),
		Entry("another refusal", 400, `{"error":"refresh-me"}`, "status 400"),
		Entry("a broken service", 503, `refresh-me`, "status 503"),
		Entry("a redirect", 302, ``, "status 302"),
		Entry("no token", 200, `{"token_type":"bearer","expires_in":60}`, "no bearer token"),
		Entry("a token of another type", 200, `{"access_token":"refresh-me","token_type":"DPoP","expires_in":60}`, "no bearer token"),
		Entry("no end", 200, `{"access_token":"refresh-me","token_type":"bearer"}`, "when the token ends"),
	)

	It("keeps a replaced refresh token even if the rest of the answer cannot be used", func() {
		answer = `{"access_token":"access","token_type":"bearer","refresh_token":"next"}`
		_, err := issue(stored(`"client":{"id":"hub"}`))
		Expect(err).To(HaveOccurred())
		Expect(kept).To(HaveLen(1))
	})

	DescribeTable("refuses a secret that is no login", func(secret, why string) {
		_, err := issue(secret)
		Expect(err).To(MatchError(ContainSubstring(why)))
		Expect(forms).To(BeEmpty())
	},
		Entry("a plain token", `1//0abc`, "not a login"),
		Entry("a mistyped field", `{"tokenURL2":"x"}`, "not a login"),
		Entry("no TLS", `{"tokenUrl":"http://login.example/token","refreshToken":"r","client":{"id":"hub"}}`, "https tokenUrl"),
		Entry("no refresh token", `{"tokenUrl":"https://login.example/token","client":{"id":"hub"}}`, "refreshToken"),
		Entry("no client", `{"tokenUrl":"https://login.example/token","refreshToken":"r"}`, "client.id"),
	)
})
