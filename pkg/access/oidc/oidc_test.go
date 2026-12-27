package oidc_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/access/oidc"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

func TestOIDC(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access by OpenID Connect")
}

type transport func(*http.Request) (int, string)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	status, body := t(r)
	recorder.WriteHeader(status)
	_, _ = recorder.WriteString(body)
	return recorder.Result(), nil
}

const endpoint = "https://login.example.com/tenant/token"

var _ = Describe("a token for whoever trusts the broker", func() {
	var (
		now    = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
		key    *rsa.PrivateKey
		issues oidc.Issuer
		at     string
		form   url.Values
		status int
		answer string
	)
	ada := &identity.Caller{Provider: "google", Subject: "1", Client: "cli", Claims: jwt.MapClaims{"email": "ada@example.com", "email_verified": true}}
	entra := func() *oidc.Role {
		return &oidc.Role{Audience: "api://AzureADTokenExchange", Exchange: &oidc.Exchange{URL: endpoint, Grant: oidc.ClientCredentials, ClientID: "app", Scopes: []string{"https://management.azure.com/.default"}}}
	}
	issue := func(role *oidc.Role) (*credential.Issued, error) {
		return issues.Issue(context.Background(), credential.Lease{Name: "reader", Role: role, Caller: ada, Until: now.Add(15 * time.Minute), Longest: time.Hour})
	}
	claims := func(token string) jwt.MapClaims {
		GinkgoHelper()
		read := jwt.MapClaims{}
		_, err := jwt.ParseWithClaims(token, read, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithTimeFunc(func() time.Time { return now }))
		Expect(err).NotTo(HaveOccurred())
		return read
	}

	BeforeEach(func() {
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		signer, err := issuer.New(issuer.Options{Address: "https://access.example.com", Keys: []*rsa.PrivateKey{key}, Now: func() time.Time { return now }})
		Expect(err).NotTo(HaveOccurred())
		at, form, status, answer = "", nil, http.StatusOK, `{"access_token":"swapped","expires_in":3600}`
		issues = oidc.Issuer{Signer: signer, Transport: transport(func(r *http.Request) (int, string) {
			Expect(r.ParseForm()).To(Succeed())
			at, form = r.Method+" "+r.URL.String(), r.PostForm
			return status, answer
		})}
	})

	It("is signed for its audience alone, and ends with the lease", func() {
		made, err := issue(&oidc.Role{Audience: "https://api.example.com"})
		Expect(err).NotTo(HaveOccurred())
		Expect(made).To(And(HaveField("Type", "oidc"), HaveField("Expires", now.Add(15*time.Minute))))
		var data map[string]string
		Expect(json.Unmarshal(made.Data, &data)).To(Succeed())
		Expect(claims(data["token"])).To(And(HaveKeyWithValue("aud", "https://api.example.com"), HaveKeyWithValue("sub", "role:reader:ada@example.com"), HaveKeyWithValue("exp", BeEquivalentTo(now.Add(15*time.Minute).Unix()))))
		Expect(at).To(BeEmpty())
	})

	It("is swapped as a client's assertion", func() {
		made, err := issue(entra())
		Expect(err).NotTo(HaveOccurred())
		Expect(*made).To(Equal(credential.Issued{Role: "reader", Type: "oidc", Expires: now.Add(time.Hour), Data: []byte(`{"token":"swapped"}`)}))
		Expect(at).To(Equal("POST " + endpoint))
		Expect(claims(form.Get("client_assertion"))).To(HaveKeyWithValue("aud", "api://AzureADTokenExchange"))
		form.Del("client_assertion")
		Expect(form).To(Equal(url.Values{"grant_type": {"client_credentials"}, "client_id": {"app"}, "scope": {"https://management.azure.com/.default"},
			"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"}}))
	})

	It("is swapped by token exchange", func() {
		_, err := issue(&oidc.Role{Audience: "https://login.example.com", Exchange: &oidc.Exchange{URL: endpoint, Grant: oidc.TokenExchange, Audience: "billing", Scopes: []string{"a", "b"}}})
		Expect(err).NotTo(HaveOccurred())
		Expect(claims(form.Get("subject_token"))).To(HaveKeyWithValue("aud", "https://login.example.com"))
		form.Del("subject_token")
		Expect(form).To(Equal(url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:token-exchange"}, "subject_token_type": {"urn:ietf:params:oauth:token-type:jwt"},
			"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"}, "audience": {"billing"}, "scope": {"a b"}}))
	})

	DescribeTable("is refused where the one that it is swapped for", func(code int, body, why string) {
		status, answer = code, body
		_, err := issue(entra())
		Expect(err).To(MatchError(And(ContainSubstring(why), Not(ContainSubstring("swapped")))))
	},
		Entry("lasts longer than any grant of the role", 200, `{"access_token":"swapped","expires_in":3601}`, "lasts 1h0m1s, longer than any grant"),
		Entry("does not say how long it lasts", 200, `{"access_token":"swapped"}`, "how long it lasts"),
		Entry("lasts for ever", 200, `{"access_token":"swapped","expires_in":9223372036854775807}`, "within a day"),
		Entry("is not there", 200, `{"expires_in":60}`, "lacks a token"),
		Entry("is not given", 400, `{"error":"invalid_client","error_description":"AADSTS700213: No matching federated identity"}`, "it answered 400: invalid_client: AADSTS700213"),
		Entry("is somewhere else", 302, "", "it answered 302"),
	)

	It("is not repeated by a refusal", func() {
		issues.Transport = transport(func(r *http.Request) (int, string) {
			Expect(r.ParseForm()).To(Succeed())
			return 400, `{"error":"bad","error_description":"what is ` + r.PostForm.Get("client_assertion") + `"}`
		})
		Expect(issue(entra())).Error().To(MatchError(ContainSubstring("what is [removed]")))
	})

	DescribeTable("needs a role that holds", func(change func(*oidc.Role), why string) {
		role := entra()
		Expect(role.Validate()).To(Succeed())
		change(role)
		Expect(role.Validate()).To(MatchError(ContainSubstring(why)))
		Expect(issue(role)).Error().To(MatchError(ContainSubstring(why)))
		Expect(at).To(BeEmpty())
	},
		Entry("without an audience", func(r *oidc.Role) { r.Audience = "" }, "audience is required"),
		Entry("for AWS", func(r *oidc.Role) { r.Audience = "sts.amazonaws.com" }, "another type of target"),
		Entry("for a cluster", func(r *oidc.Role) { r.Audience = "telltale:staging" }, "another type of target"),
		Entry("with an endpoint in the clear", func(r *oidc.Role) { r.Exchange.URL = "http://login.example.com" }, "exchange: url"),
		Entry("with an endpoint on a private network", func(r *oidc.Role) { r.Exchange.URL = "https://login.internal" }, "exchange: url"),
		Entry("with a grant that is none", func(r *oidc.Role) { r.Exchange.Grant = "password" }, "grant"),
		Entry("without the client", func(r *oidc.Role) { r.Exchange.ClientID = "" }, "clientId is required"),
		Entry("with two scopes in one", func(r *oidc.Role) { r.Exchange.Scopes = []string{"a b"} }, "not one scope"),
		Entry("with an audience that nobody reads", func(r *oidc.Role) { r.Exchange.Audience = "x" }, "audience has no effect"),
	)

	It("goes to a command in the variable that somebody named for each", func() {
		of := func(role string) credential.Issued {
			return credential.Issued{Role: role, Type: "oidc", Data: []byte(`{"token":"of-` + role + `"}`)}
		}
		both := []credential.Issued{of("a"), of("b")}
		made, err := oidc.Installer{}.Install(both, credential.Options{Variables: map[string]string{"a": "A_TOKEN", "b": "B_TOKEN"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(made.Set).To(Equal(map[string]string{"A_TOKEN": "of-a", "B_TOKEN": "of-b"}))
		Expect(oidc.Installer{}.Install(both, credential.Options{Variables: map[string]string{"a": "A_TOKEN"}})).Error().To(MatchError(ContainSubstring("--variable b=API_TOKEN")))
		Expect(oidc.Installer{}.Install(both, credential.Options{Variables: map[string]string{"a": "X", "b": "X"}})).Error().To(MatchError(ContainSubstring("two roles")))
	})
})
