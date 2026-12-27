package github_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/github"
)

func TestGitHub(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access to GitHub")
}

type transport func(*http.Request) (int, string)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	status, body := t(r)
	recorder.WriteHeader(status)
	_, _ = recorder.WriteString(body)
	return recorder.Result(), nil
}

var _ = Describe("a token of a GitHub App", func() {
	var (
		ctx    = context.Background()
		now    = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
		key    *rsa.PrivateKey
		secret map[string]string
		asked  *http.Request
		sent   string
		answer func() (int, string)
		issues *github.Issuer
	)
	role := &github.Role{App: &github.App{Credential: "deploy-app", Repositories: []string{"storefront"}, Permissions: map[string]string{"contents": "write"}}}
	lease := credential.Lease{Name: "review", Role: role, Until: now.Add(15 * time.Minute), Longest: time.Hour}

	BeforeEach(func() {
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		// As GitHub gives them out.
		secret = map[string]string{"DEPLOY_APP_KEY": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))}
		answer = func() (int, string) {
			return http.StatusCreated, `{"token":"ghs_the-token","expires_at":"2030-01-01T01:00:00Z"}`
		}
		asked = nil
		issues = &github.Issuer{
			Apps: map[string]github.Installed{"deploy-app": {ClientID: "Iv1.example", InstallationID: 5678, Key: "DEPLOY_APP_KEY"}}, Now: func() time.Time { return now },
			Sign: github.Secrets(func(name string) (string, error) {
				if secret[name] == "" {
					return "", errors.New(name + " is not bound")
				}
				return secret[name], nil
			}),
			Transport: transport(func(r *http.Request) (int, string) {
				body, err := io.ReadAll(r.Body)
				Expect(err).NotTo(HaveOccurred())
				asked, sent = r, string(body)
				return answer()
			}),
		}
	})

	It("is for the role's repositories and permissions alone, and says when the lease and GitHub end it", func() {
		made, err := issues.Issue(ctx, lease)
		Expect(err).NotTo(HaveOccurred())
		Expect(*made).To(Equal(credential.Issued{Role: "review", Type: "github", Expires: now.Add(15 * time.Minute), Data: []byte(`{"token":"ghs_the-token","ends":"2030-01-01T01:00:00Z"}`)}))
		Expect(asked.Method + " " + asked.URL.String()).To(Equal("POST https://api.github.com/app/installations/5678/access_tokens"))
		Expect(sent).To(MatchJSON(`{"repositories":["storefront"],"permissions":{"contents":"write"}}`))
		claims := jwt.MapClaims{}
		_, err = jwt.ParseWithClaims(strings.TrimPrefix(asked.Header.Get("Authorization"), "Bearer "), claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithTimeFunc(func() time.Time { return now }))
		Expect(err).NotTo(HaveOccurred())
		Expect(claims).To(Equal(jwt.MapClaims{"iss": "Iv1.example", "iat": float64(now.Add(-time.Minute).Unix()), "exp": float64(now.Add(5 * time.Minute).Unix())}))
	})

	It("is not to be had where GitHub refuses, which is told without the App's signature", func() {
		answer = func() (int, string) {
			return http.StatusUnprocessableEntity, `{"message":"The permissions requested are not granted to this installation. ` + strings.TrimPrefix(asked.Header.Get("Authorization"), "Bearer ") + `"}`
		}
		_, err := issues.Issue(ctx, lease)
		Expect(err).To(MatchError(And(ContainSubstring("deploy-app: it answered 422: The permissions requested are not granted"), Not(ContainSubstring("eyJ")))))
		for _, body := range []string{`{}`, `{"token":"x"}`, `<html>`} {
			answer = func() (int, string) { return http.StatusCreated, body }
			Expect(issues.Issue(ctx, lease)).Error().To(HaveOccurred(), body)
		}
	})

	DescribeTable("needs an App that the broker knows", func(change func(), why string) {
		Expect(issues.Check(role)).To(Succeed())
		change()
		Expect(issues.Issue(ctx, lease)).Error().To(MatchError(And(ContainSubstring(why), Not(ContainSubstring("the-secret-text")))))
		Expect(asked).To(BeNil())
	},
		Entry("that is described", func() { issues.Apps = nil }, `GitHub App "deploy-app" is not one`),
		Entry("with a key", func() { secret = nil }, "DEPLOY_APP_KEY is not bound"),
		Entry("whose key can be read", func() { secret["DEPLOY_APP_KEY"] = "the-secret-text" }, "not an RSA key in PEM"),
	)

	It("takes a key in PKCS #8 too, and ends with GitHub where that is sooner", func() {
		der, err := x509.MarshalPKCS8PrivateKey(key)
		Expect(err).NotTo(HaveOccurred())
		secret["DEPLOY_APP_KEY"] = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
		answer = func() (int, string) {
			return http.StatusCreated, `{"token":"ghs_the-token","expires_at":"2030-01-01T00:05:00Z"}`
		}
		made, err := issues.Issue(ctx, lease)
		Expect(err).NotTo(HaveOccurred())
		Expect(made.Expires).To(BeTemporally("==", now.Add(5*time.Minute)))
	})

	It("is never asked for without limits, which would be all that the App can do", func() {
		for _, app := range []github.App{{Credential: "deploy-app", Permissions: role.App.Permissions}, {Credential: "deploy-app", Repositories: role.App.Repositories}} {
			unlimited := lease
			unlimited.Role = &github.Role{App: &app}
			Expect(issues.Issue(ctx, unlimited)).Error().To(MatchError(ContainSubstring("required")))
		}
		Expect(asked).To(BeNil())
	})

	It("is of an App whose settings name its key and do not have it", func() {
		Expect(github.ParseApps("")).To(BeEmpty())
		Expect(github.ParseApps(`{"a":{"client_id":"Iv1.example","installation_id":7,"key":"A_KEY"}}`)).To(Equal(map[string]github.Installed{"a": {ClientID: "Iv1.example", InstallationID: 7, Key: "A_KEY"}}))
		key := secret["DEPLOY_APP_KEY"]
		quoted := strconv.Quote(key)
		for _, text := range []string{
			`{"a":{"client_id":"x","installation_id":7,"key":` + quoted + `}}`, `{"a":{"client_id":"x","installation_id":7}}`, `{"a":{"client_id":"x","key":"K"}}`,
			`{"a":{"installation_id":7,"key":"K"}}`, `{"a":{"pem":` + quoted + `}}`, key,
		} {
			_, err := github.ParseApps(text)
			Expect(err).To(MatchError(Not(ContainSubstring("BEGIN"))), text)
		}
	})

	Describe("in a command", func() {
		issued := credential.Issued{Role: "review", Type: "github", Expires: now, Data: []byte(`{"token":"ghs_the-token","ends":"2030-01-01T01:00:00Z"}`)}
		options := credential.Options{Lookup: func(string) (string, bool) { return "", false }}

		It("is what git uses for github.com, and for no other host", func() {
			options := options
			options.Lookup = func(name string) (string, bool) { return "1", name == "GIT_CONFIG_COUNT" }
			made, err := github.Installer{}.Install([]credential.Issued{issued}, options)
			Expect(err).NotTo(HaveOccurred())
			Expect(made.Set).To(And(HaveKeyWithValue("GH_TOKEN", "ghs_the-token"), HaveKeyWithValue("GITHUB_TOKEN", "ghs_the-token")))
			fill := func(host string) (string, error) {
				command := exec.Command("git", "credential", "fill")
				command.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
				environment := map[string]string{"PATH": "/usr/bin:/bin:/opt/homebrew/bin:/usr/local/bin", "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_TERMINAL_PROMPT": "0",
					// What the person had set before, which the new ones go after: another way to sign in.
					"GIT_CONFIG_KEY_0": "credential.https://github.com.helper", "GIT_CONFIG_VALUE_0": "!echo password=other; echo username=other; :"}
				maps.Copy(environment, made.Set)
				for name, value := range environment {
					command.Env = append(command.Env, name+"="+value)
				}
				out, err := command.Output()
				return string(out), err
			}
			Expect(fill("github.com")).To(And(ContainSubstring("username=x-access-token\n"), ContainSubstring("password=ghs_the-token\n")))
			out, err := fill("github.example.com")
			Expect(err).To(HaveOccurred())
			Expect(out).NotTo(ContainSubstring("ghs_"))
		})

		It("is revoked afterwards, or said to last", func() {
			var request *http.Request
			status := http.StatusNoContent
			options := options
			options.Transport = transport(func(r *http.Request) (int, string) { request = r; return status, "" })
			made, err := github.Installer{}.Install([]credential.Issued{issued}, options)
			Expect(err).NotTo(HaveOccurred())
			Expect(made.Release(ctx)).To(Succeed())
			Expect(request.Method + " " + request.URL.String() + " " + request.Header.Get("Authorization")).To(Equal("DELETE https://api.github.com/installation/token Bearer ghs_the-token"))
			status = http.StatusBadGateway
			Expect(made.Release(ctx)).To(MatchError(And(ContainSubstring("could not be revoked, and works until "+now.Add(time.Hour).Local().Format("15:04")), Not(ContainSubstring("ghs_")))))
		})

		It("is one alone, and several are revoked", func() {
			revoked := 0
			options := options
			options.Transport = transport(func(*http.Request) (int, string) { revoked++; return http.StatusNoContent, "" })
			made, err := github.Installer{}.Install([]credential.Issued{issued, issued}, options)
			Expect(err).To(MatchError(ContainSubstring("one credential at a time")))
			Expect(made.Set).To(BeEmpty())
			Expect(made.Release(ctx)).To(Succeed())
			Expect(revoked).To(Equal(2))
		})
	})
})
