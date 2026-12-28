package issuer_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

func TestIssuer(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access issuer")
}

const address = "https://access.example.com"

func key(bits int) *rsa.PrivateKey {
	made, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		panic(err)
	}
	return made
}

var first, second = key(2048), key(2048)

func encode(made *rsa.PrivateKey) string {
	GinkgoHelper()
	der, err := x509.MarshalPKCS8PrivateKey(made)
	Expect(err).NotTo(HaveOccurred())
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// through answers an identity.Verifier from the issuer itself.
type through struct{ http.Handler }

func (t through) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	t.ServeHTTP(w, r)
	return w.Result(), nil
}

var _ = Describe("Issuer", func() {
	var (
		now    time.Time
		signer *issuer.Issuer
	)
	token := func() issuer.Token {
		return issuer.Token{Subject: "role:admin:ada@example.com", Audience: "sts.amazonaws.com", Groups: []string{"telltale:admin"}, Until: now.Add(15 * time.Minute)}
	}
	build := func(keys ...*rsa.PrivateKey) *issuer.Issuer {
		GinkgoHelper()
		made, err := issuer.New(issuer.Options{Address: address, Keys: keys, Now: func() time.Time { return now }})
		Expect(err).NotTo(HaveOccurred())
		return made
	}
	verify := func(published *issuer.Issuer, raw, audience string) (*identity.Caller, error) {
		GinkgoHelper()
		verifier, err := identity.New(identity.Config{Issuer: address, Audience: audience}, through{published})
		Expect(err).NotTo(HaveOccurred())
		return verifier.Verify(raw)
	}

	BeforeEach(func() {
		now = time.Now().Truncate(time.Second)
		signer = build(first)
	})

	It("signs what anybody can check with its published keys", func() {
		raw, err := signer.Sign(token())
		Expect(err).NotTo(HaveOccurred())
		caller, err := verify(signer, raw, "sts.amazonaws.com")
		Expect(err).NotTo(HaveOccurred())
		Expect(caller.Subject).To(Equal("role:admin:ada@example.com"))
		id := caller.Claims["jti"]
		Expect(id).NotTo(BeEmpty())
		delete(caller.Claims, "jti")
		Expect(caller.Claims).To(Equal(jwt.MapClaims{"iss": address, "aud": "sts.amazonaws.com", "sub": "role:admin:ada@example.com", "groups": []any{"telltale:admin"},
			"iat": float64(now.Unix()), "nbf": float64(now.Unix()), "exp": float64(now.Add(15 * time.Minute).Unix())}))
		_, err = verify(signer, raw, "another")
		Expect(err).To(HaveOccurred())

		again, err := signer.Sign(token())
		Expect(err).NotTo(HaveOccurred())
		caller, err = verify(signer, again, "sts.amazonaws.com")
		Expect(err).NotTo(HaveOccurred())
		Expect(caller.Claims["jti"]).NotTo(Equal(id))
	})

	It("writes times as whole numbers, which AWS insists on", func() {
		now = now.Add(300 * time.Millisecond)
		raw, err := signer.Sign(token())
		Expect(err).NotTo(HaveOccurred())
		payload, err := base64.RawURLEncoding.DecodeString(strings.Split(raw, ".")[1])
		Expect(err).NotTo(HaveOccurred())
		Expect(string(payload)).To(MatchRegexp(`"exp":\d{10}[,}]`))
	})

	It("signs with its first key, and still publishes the others", func() {
		old, err := signer.Sign(token())
		Expect(err).NotTo(HaveOccurred())
		rotated := build(second, first)
		_, err = verify(rotated, old, "sts.amazonaws.com")
		Expect(err).NotTo(HaveOccurred())
		fresh, err := rotated.Sign(token())
		Expect(err).NotTo(HaveOccurred())
		_, err = verify(build(second), fresh, "sts.amazonaws.com")
		Expect(err).NotTo(HaveOccurred())
	})

	It("publishes no part of a key that is private", func() {
		w := httptest.NewRecorder()
		signer.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil))
		var set struct {
			Keys []map[string]string `json:"keys"`
		}
		Expect(json.Unmarshal(w.Body.Bytes(), &set)).To(Succeed())
		Expect(set.Keys).To(HaveLen(1))
		Expect(set.Keys[0]).To(And(HaveLen(6), HaveKeyWithValue("kty", "RSA"), HaveKeyWithValue("alg", "RS256"), HaveKeyWithValue("use", "sig"), HaveKeyWithValue("e", "AQAB"), HaveKey("kid"), HaveKey("n")))
	})

	It("says where its keys are, and takes only reads", func() {
		w := httptest.NewRecorder()
		signer.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil))
		Expect(w.Header().Get("Content-Type")).To(Equal("application/json"))
		Expect(w.Body.String()).To(MatchJSON(`{"issuer":"` + address + `","jwks_uri":"` + address + `/.well-known/jwks.json","response_types_supported":["id_token"],"subject_types_supported":["public"],"id_token_signing_alg_values_supported":["RS256"]}`))
		exchanging, err := issuer.New(issuer.Options{Address: address, Keys: []*rsa.PrivateKey{first}, TokenEndpoint: address + "/token", GrantTypes: []string{"a", "b"}})
		Expect(err).NotTo(HaveOccurred())
		w = httptest.NewRecorder()
		exchanging.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/.well-known/openid-configuration", nil))
		Expect(w.Body.String()).To(And(ContainSubstring(`"token_endpoint":"`+address+`/token"`), ContainSubstring(`"grant_types_supported":["a","b"]`)))
		w = httptest.NewRecorder()
		signer.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/.well-known/jwks.json", nil))
		Expect(w.Code).To(Equal(http.StatusMethodNotAllowed))
		w = httptest.NewRecorder()
		signer.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/other", nil))
		Expect(w.Code).To(Equal(http.StatusNotFound))
		Expect(issuer.Handles("/.well-known/jwks.json")).To(BeTrue())
		Expect(issuer.Handles("/.well-known/oauth-authorization-server")).To(BeFalse())
	})

	DescribeTable("does not sign", func(change func(*issuer.Token)) {
		wrong := token()
		change(&wrong)
		_, err := signer.Sign(wrong)
		Expect(err).To(HaveOccurred())
	},
		Entry("for nobody", func(t *issuer.Token) { t.Subject = "" }),
		Entry("for no audience", func(t *issuer.Token) { t.Audience = "" }),
		Entry("without an end", func(t *issuer.Token) { t.Until = time.Time{} }),
		Entry("what is over", func(t *issuer.Token) { t.Until = now }),
		Entry("for more than an hour", func(t *issuer.Token) { t.Until = now.Add(time.Hour + time.Second) }),
	)

	DescribeTable("does not start with", func(change func(*issuer.Options)) {
		options := issuer.Options{Address: address, Keys: []*rsa.PrivateKey{first}}
		change(&options)
		_, err := issuer.New(options)
		Expect(err).To(HaveOccurred())
	},
		Entry("no key", func(o *issuer.Options) { o.Keys = nil }),
		Entry("an empty key", func(o *issuer.Options) { o.Keys = []*rsa.PrivateKey{nil} }),
		Entry("one key twice", func(o *issuer.Options) { o.Keys = append(o.Keys, first) }),
		Entry("http", func(o *issuer.Options) { o.Address = "http://access.example.com" }),
		Entry("a slash at the end", func(o *issuer.Options) { o.Address += "/" }),
	)

	It("reads a key as openssl writes it, and none that is weak", func() {
		read, err := issuer.ParseKey(encode(first))
		Expect(err).NotTo(HaveOccurred())
		Expect(read.Equal(first)).To(BeTrue())
		for _, wrong := range []string{"", "secret", encode(first) + encode(second), encode(key(1024))} {
			_, err := issuer.ParseKey(wrong)
			Expect(err).To(HaveOccurred())
			if wrong != "" {
				Expect(err.Error()).NotTo(ContainSubstring(wrong))
			}
		}
	})
})

var _ = Describe("The subject of a role", func() {
	person := func(claims jwt.MapClaims) *identity.Caller {
		return &identity.Caller{Provider: "google", Subject: "1234", Client: "cli", Claims: claims}
	}

	It("has a person's email", func() {
		Expect(issuer.Subject("admin", person(jwt.MapClaims{"email": "Ada@Example.com", "email_verified": true}))).To(Equal("role:admin:ada@example.com"))
	})

	It("has a workload's issuer and subject, in a form that no person's has", func() {
		job := &identity.Caller{Provider: "https://ci.example.com/x", Subject: "repo:acme/app:ref:refs/heads/main",
			Claims: jwt.MapClaims{"email": "ada@example.com", "email_verified": true}}
		subject, err := issuer.Subject("deploy", job)
		Expect(err).NotTo(HaveOccurred())
		Expect(subject).To(Equal("workload:deploy:https:%2F%2Fci.example.com%2Fx/repo:acme/app:ref:refs/heads/main"))
		of, ok := issuer.ParseWorkload(subject)
		Expect(ok).To(BeTrue())
		Expect(of).To(Equal(issuer.Workload{Role: "deploy", Issuer: "https://ci.example.com/x", Subject: "repo:acme/app:ref:refs/heads/main"}))
	})

	It("is no workload's for a person, a service of the broker or anything cut short", func() {
		for _, other := range []string{"role:admin:ada@example.com", "service:groups", "alice@acme.com", "", "workload:", "workload:deploy", "workload:deploy:ci", "workload:deploy:ci/", "workload:deploy:/x", "workload::ci/x", "workload:de ploy:ci/x", "workload:deploy:%zz/x"} {
			_, ok := issuer.ParseWorkload(other)
			Expect(ok).To(BeFalse(), other)
		}
	})

	DescribeTable("is refused", func(role string, caller *identity.Caller) {
		_, err := issuer.Subject(role, caller)
		Expect(err).To(HaveOccurred())
	},
		Entry("without a role", "", person(jwt.MapClaims{"email": "ada@example.com", "email_verified": true})),
		Entry("for a role that could be read as another", "admin:x", person(jwt.MapClaims{"email": "ada@example.com", "email_verified": true})),
		Entry("without a caller", "admin", nil),
		Entry("without an email", "admin", person(jwt.MapClaims{"email_verified": true})),
		Entry("with an email that is not verified", "admin", person(jwt.MapClaims{"email": "ada@example.com"})),
		Entry("with an email that is not one", "admin", person(jwt.MapClaims{"email": "ada", "email_verified": true})),
		Entry("with an email that has a space", "admin", person(jwt.MapClaims{"email": "ada @example.com", "email_verified": true})),
		Entry("for a workload that is nobody", "admin", &identity.Caller{Provider: "github"}),
	)
})
