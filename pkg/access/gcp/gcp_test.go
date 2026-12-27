package gcp_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/gcp"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

func TestGCP(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access to Google Cloud")
}

type transport func(*http.Request) (int, string)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	status, body := t(r)
	recorder.WriteHeader(status)
	_, _ = recorder.WriteString(body)
	return recorder.Result(), nil
}

const (
	provider = "projects/123/locations/global/workloadIdentityPools/telltale/providers/broker"
	account  = "reporting@acme.iam.gserviceaccount.com"
)

var _ = Describe("a token of a service account", func() {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	ada := &identity.Caller{Provider: "google", Subject: "1", Client: "cli", Claims: jwt.MapClaims{"email": "ada@example.com", "email_verified": true}}
	scopes := []string{"https://www.googleapis.com/auth/bigquery.readonly"}
	lease := credential.Lease{Name: "reporting", Role: &gcp.Role{ServiceAccount: &gcp.ServiceAccount{Email: account, Scopes: scopes}}, Caller: ada, Until: now.Add(4 * time.Minute)}
	var (
		key    *rsa.PrivateKey
		issues gcp.Issuer
		refuse string
		given  string
	)

	BeforeEach(func() {
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		signer, err := issuer.New(issuer.Options{Address: "https://access.example.com", Keys: []*rsa.PrivateKey{key}, Now: func() time.Time { return now }})
		Expect(err).NotTo(HaveOccurred())
		refuse, given = "", `{"accessToken":"ya29"}`
		issues = gcp.Issuer{Signer: signer, Federation: gcp.Federation{Provider: provider, Transport: transport(func(r *http.Request) (int, string) {
			if r.URL.Host == refuse {
				return http.StatusForbidden, `{"error":{"message":"a secret detail"}}`
			}
			text, err := io.ReadAll(r.Body)
			Expect(err).NotTo(HaveOccurred())
			var body map[string]any
			Expect(json.Unmarshal(text, &body)).To(Succeed())
			switch r.URL.String() {
			case "https://sts.googleapis.com/v1/token":
				claims := jwt.MapClaims{}
				_, err := jwt.ParseWithClaims(body["subjectToken"].(string), claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithTimeFunc(func() time.Time { return now }))
				Expect(err).NotTo(HaveOccurred())
				Expect(claims).To(And(HaveKeyWithValue("sub", "role:reporting:ada@example.com"), HaveKeyWithValue("aud", "https://iam.googleapis.com/"+provider)))
				return http.StatusOK, `{"access_token":"federated"}`
			case "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" + account + ":generateAccessToken":
				Expect(r.Header.Get("Authorization")).To(Equal("Bearer federated"))
				Expect(body).To(Equal(map[string]any{"scope": []any{scopes[0]}, "lifetime": "240s"}))
				return http.StatusOK, given
			}
			return http.StatusNotFound, ""
		})}}
	})

	It("is had without a key, and ends with the lease", func() {
		Expect(issues.Check(lease.Role)).To(Succeed())
		made, err := issues.Issue(context.Background(), lease)
		Expect(err).NotTo(HaveOccurred())
		Expect(*made).To(Equal(credential.Issued{Role: "reporting", Type: "gcp", Expires: lease.Until, Data: []byte(`{"token":"ya29"}`)}))
		installed, err := gcp.Installer{}.Install([]credential.Issued{*made}, credential.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(installed.Set).To(Equal(map[string]string{"CLOUDSDK_AUTH_ACCESS_TOKEN": "ya29", "GOOGLE_OAUTH_ACCESS_TOKEN": "ya29"}))
		Expect(installed.Unset).To(ContainElement("GOOGLE_APPLICATION_CREDENTIALS"))
		Expect(gcp.Installer{}.Install([]credential.Issued{*made, *made}, credential.Options{})).Error().To(MatchError(ContainSubstring("one credential at a time")))
	})

	It("is not had where Google refuses, or gives none", func() {
		for _, host := range []string{"sts.googleapis.com", "iamcredentials.googleapis.com"} {
			refuse = host
			Expect(issues.Issue(context.Background(), lease)).Error().To(MatchError(And(ContainSubstring("403"), Not(ContainSubstring("secret detail")))))
		}
		refuse, given = "", `{}`
		Expect(issues.Issue(context.Background(), lease)).Error().To(MatchError(ContainSubstring("lacks a token")))
	})

	It("needs a provider that trusts the broker", func() {
		issues.Provider = ""
		Expect(issues.Check(lease.Role)).To(MatchError(ContainSubstring("workloadIdentityPools")))
	})
})
