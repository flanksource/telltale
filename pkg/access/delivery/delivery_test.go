package delivery_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/delivery"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

func TestDelivery(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access delivery")
}

const (
	address = "https://access.example.com"
	assumed = `<AssumeRoleWithWebIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleWithWebIdentityResult>` +
		`<Credentials><AccessKeyId>ASIAEXAMPLE</AccessKeyId><SecretAccessKey>the-secret</SecretAccessKey><SessionToken>the-session</SessionToken><Expiration>2030-01-01T00:15:00Z</Expiration></Credentials>` +
		`</AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`
	refusal = `<ErrorResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><Error><Type>Sender</Type><Code>AccessDenied</Code><Message>Not authorized to perform sts:AssumeRoleWithWebIdentity</Message></Error></ErrorResponse>`
)

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

var _ = Describe("the delivery of credentials", func() {
	var (
		ctx    = context.Background()
		now    = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
		key    *rsa.PrivateKey
		at     string
		by     time.Time // when the request gives up
		form   url.Values
		status int
		answer string
		start  func() *delivery.Delivery
	)
	ada := &identity.Caller{Provider: "google", Subject: "1", Client: "cli", Claims: jwt.MapClaims{"email": "Ada@example.com", "email_verified": true}}
	job := &identity.Caller{Provider: "github", Subject: "repo:acme/app:ref:refs/heads/main"}

	BeforeEach(func() {
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		at, form, status, answer = "", nil, http.StatusOK, assumed
		start = func() *delivery.Delivery {
			GinkgoHelper()
			signer, err := issuer.New(issuer.Options{Address: address, Keys: []*rsa.PrivateKey{key}, Now: func() time.Time { return now }})
			Expect(err).NotTo(HaveOccurred())
			made, err := delivery.New(delivery.Options{
				Issuer:   signer,
				Clusters: map[string]delivery.Cluster{"staging": {Server: "https://staging.example.com:6443"}},
				Transport: transport(func(r *http.Request) (*http.Response, error) {
					at = r.URL.String()
					by, _ = r.Context().Deadline()
					Expect(r.ParseForm()).To(Succeed())
					form = r.PostForm
					return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(answer)), Request: r}, nil
				}),
			})
			Expect(err).NotTo(HaveOccurred())
			return made
		}
	})

	lease := func(target access.Target, lasting time.Duration) *broker.Lease {
		return &broker.Lease{Grant: broker.Grant{Role: "inventory", Policy: "p"}, Target: target, Until: now.Add(lasting)}
	}
	claims := func(token string) jwt.MapClaims {
		GinkgoHelper()
		read := jwt.MapClaims{}
		_, err := jwt.ParseWithClaims(token, read, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithTimeFunc(func() time.Time { return now }))
		Expect(err).NotTo(HaveOccurred())
		return read
	}
	statements := func() (listed []map[string]any) {
		GinkgoHelper()
		var policy struct{ Statement []map[string]any }
		Expect(json.Unmarshal([]byte(form.Get("Policy")), &policy)).To(Succeed())
		return policy.Statement
	}
	over := func(until string) map[string]any {
		return map[string]any{"Effect": "Deny", "Action": "*", "Resource": "*", "Condition": map[string]any{"DateGreaterThanEquals": map[string]any{"aws:CurrentTime": until}}}
	}
	aws := access.Target{AWS: &access.AWS{Role: "arn:aws:iam::123456789012:role/staging-inventory", Region: "eu-west-1"}}

	Describe("for AWS", func() {
		It("assumes the role itself, in the name of who holds the grant", func() {
			made, err := start().Deliver(ctx, ada, lease(aws, 15*time.Minute))
			Expect(err).NotTo(HaveOccurred())
			Expect(*made).To(Equal(api.Credential{Role: "inventory", Expires: now.Add(15 * time.Minute),
				AWS: &api.AWS{AccessKeyID: "ASIAEXAMPLE", SecretAccessKey: "the-secret", SessionToken: "the-session", Region: "eu-west-1"}}))
			Expect(at).To(Equal("https://sts.eu-west-1.amazonaws.com/"))
			Expect(by).To(BeTemporally("~", time.Now().Add(8*time.Second), 3*time.Second), "AWS may never answer")
			Expect(claims(form.Get("WebIdentityToken"))).To(And(HaveKeyWithValue("sub", "role:inventory:ada@example.com"), HaveKeyWithValue("aud", "sts.amazonaws.com"), HaveKeyWithValue("iss", address)))
			form.Del("WebIdentityToken")
			form.Del("Policy")
			Expect(form).To(Equal(url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "Version": {"2011-06-15"}, "RoleArn": {aws.AWS.Role}, "RoleSessionName": {"ada@example.com"}, "DurationSeconds": {"900"}}))
		})

		It("has AWS end a session with its grant, which can be before the shortest that AWS knows", func() {
			made, err := start().Deliver(ctx, ada, lease(aws, 4*time.Minute))
			Expect(err).NotTo(HaveOccurred())
			Expect(made.Expires).To(Equal(now.Add(4 * time.Minute)))
			Expect(statements()).To(Equal([]map[string]any{{"Effect": "Allow", "Action": "*", "Resource": "*"}, over("2030-01-01T00:04:00Z")}))
		})

		DescribeTable("keeps the session policy of the role", func(statement string) {
			narrow := *aws.AWS
			narrow.SessionPolicy = `{"Version":"2012-10-17","Statement":` + statement + `}`
			_, err := start().Deliver(ctx, ada, lease(access.Target{AWS: &narrow}, 15*time.Minute))
			Expect(err).NotTo(HaveOccurred())
			Expect(statements()).To(Equal([]map[string]any{{"Effect": "Allow", "Action": "ec2:DescribeInstances", "Resource": "*"}, over("2030-01-01T00:15:00Z")}))
			Expect(form.Get("Policy")).To(ContainSubstring(`"Version":"2012-10-17"`))
		},
			Entry("with a list", `[{"Effect":"Allow","Action":"ec2:DescribeInstances","Resource":"*"}]`),
			Entry("with one statement", `{"Effect":"Allow","Action":"ec2:DescribeInstances","Resource":"*"}`),
		)

		DescribeTable("asks nobody where the role is not one to assume", func(why string, change func(*access.AWS)) {
			role := *aws.AWS
			change(&role)
			_, err := start().Deliver(ctx, ada, lease(access.Target{AWS: &role}, 15*time.Minute))
			Expect(err).To(MatchError(ContainSubstring(why)))
			Expect(at).To(BeEmpty())
		},
			Entry("a session policy that allows nothing", "Statement", func(a *access.AWS) { a.SessionPolicy = `{"Version":"2012-10-17"}` }),
			Entry("a session policy that is a list", "sessionPolicy", func(a *access.AWS) { a.SessionPolicy = `[]` }),
			Entry("a region that is another host", "region", func(a *access.AWS) { a.Region = "evil.example.com/x" }),
			Entry("a partition on another network", "partition", func(a *access.AWS) { a.Role = "arn:aws-iso:iam::123456789012:role/x" }),
		)

		It("finds China's endpoint, and names a job within what AWS takes", func() {
			china := access.Target{AWS: &access.AWS{Role: "arn:aws-cn:iam::123456789012:role/x", Region: "cn-north-1"}}
			_, err := start().Deliver(ctx, &identity.Caller{Provider: "github", Subject: job.Subject + strings.Repeat("x", 80)}, lease(china, 15*time.Minute))
			Expect(err).NotTo(HaveOccurred())
			Expect(at).To(Equal("https://sts.cn-north-1.amazonaws.com.cn/"))
			Expect(form.Get("RoleSessionName")).To(MatchRegexp(`^repo-acme-app-ref-refs-heads-mainx+$`))
			Expect(form.Get("RoleSessionName")).To(HaveLen(64))
			Expect(claims(form.Get("WebIdentityToken"))["sub"]).To(HavePrefix("workload:inventory:github/repo:acme/app"))
		})

		It("says why AWS refused, and nothing that it sent", func() {
			status, answer = http.StatusForbidden, refusal
			_, err := start().Deliver(ctx, ada, lease(aws, 15*time.Minute))
			Expect(err).To(MatchError(And(ContainSubstring("AccessDenied: Not authorized to perform sts:AssumeRoleWithWebIdentity"), Not(ContainSubstring(form.Get("WebIdentityToken"))))))
		})

		DescribeTable("takes no answer without a credential", func(code int, text string) {
			status, answer = code, text
			Expect(start().Deliver(ctx, ada, lease(aws, 15*time.Minute))).Error().To(HaveOccurred())
		},
			Entry("no XML", 502, "<html>"), Entry("an empty one", 200, "<AssumeRoleWithWebIdentityResponse/>"), Entry("a success that is not", 302, assumed))
	})

	Describe("for Kubernetes", func() {
		cluster := func(name string) access.Target {
			return access.Target{Kubernetes: &access.Kubernetes{Cluster: name, ClusterRole: "view"}}
		}

		It("signs a token for that cluster alone, in the group of the role", func() {
			made, err := start().Deliver(ctx, ada, lease(cluster("staging"), 4*time.Minute))
			Expect(err).NotTo(HaveOccurred())
			Expect(at).To(BeEmpty())
			read := claims(made.Kubernetes.Token)
			Expect(read).To(And(HaveKeyWithValue("aud", "telltale:staging"), HaveKeyWithValue("sub", "role:inventory:ada@example.com"), HaveKeyWithValue("groups", []any{"telltale:inventory"}), HaveKeyWithValue("exp", BeEquivalentTo(now.Add(4*time.Minute).Unix()))))
			made.Kubernetes.Token = ""
			Expect(*made).To(Equal(api.Credential{Role: "inventory", Expires: now.Add(4 * time.Minute), Kubernetes: &api.Kubernetes{Cluster: "staging", Server: "https://staging.example.com:6443"}}))
		})

		It("refuses a cluster that nobody described", func() {
			Expect(start().Deliver(ctx, ada, lease(cluster("production"), time.Minute))).Error().To(MatchError(ContainSubstring(`cluster "production"`)))
		})
	})

	Describe("for GitHub", func() {
		var (
			appKey  *rsa.PrivateKey
			text    string
			unread  error
			request *http.Request
			body    map[string]any
			made    *delivery.Delivery
		)
		runners := access.GitHubApp{Credential: "runner-app", Repositories: []string{"app", "site"}, Permissions: map[string]string{"administration": "write", "metadata": "read"}}
		target := func(app access.GitHubApp) access.Target { return access.Target{GitHub: &access.GitHub{App: &app}} }
		pemOf := func(kind string, der []byte) string {
			return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
		}

		BeforeEach(func() {
			var err error
			appKey, err = rsa.GenerateKey(rand.Reader, 2048)
			Expect(err).NotTo(HaveOccurred())
			text, unread, request, body = pemOf("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(appKey)), nil, nil, nil
			status, answer = http.StatusCreated, `{"token":"ghs_1","expires_at":"2030-01-01T01:00:00Z","permissions":{"administration":"write"}}`
			signer, err := issuer.New(issuer.Options{Address: address, Keys: []*rsa.PrivateKey{key}, Now: func() time.Time { return now }})
			Expect(err).NotTo(HaveOccurred())
			made, err = delivery.New(delivery.Options{Issuer: signer,
				Apps: map[string]delivery.App{"runner-app": {ClientID: "Iv1.example", InstallationID: 7, Key: func() (string, error) { return text, unread }}},
				Transport: transport(func(r *http.Request) (*http.Response, error) {
					request = r
					Expect(json.NewDecoder(r.Body).Decode(&body)).To(Succeed())
					return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(answer)), Request: r}, nil
				})})
			Expect(err).NotTo(HaveOccurred())
		})

		It("asks as the App for the repositories and permissions of the role alone", func() {
			credential, err := made.Deliver(ctx, job, lease(target(runners), 15*time.Minute))
			Expect(err).NotTo(HaveOccurred())
			Expect(*credential).To(Equal(api.Credential{Role: "inventory", Expires: now.Add(15 * time.Minute), GitHub: &api.GitHub{Token: "ghs_1"}}))
			Expect(request.Method + " " + request.URL.String()).To(Equal("POST https://api.github.com/app/installations/7/access_tokens"))
			Expect(request.Header.Get("User-Agent")).NotTo(BeEmpty())
			Expect(body).To(Equal(map[string]any{"repositories": []any{"app", "site"}, "permissions": map[string]any{"administration": "write", "metadata": "read"}}))
			read := jwt.RegisteredClaims{}
			_, err = jwt.ParseWithClaims(strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer "), &read, func(*jwt.Token) (any, error) { return &appKey.PublicKey, nil }, jwt.WithValidMethods([]string{"RS256"}))
			Expect(err).NotTo(HaveOccurred())
			Expect(read.Issuer).To(Equal("Iv1.example"))
			Expect(read.ExpiresAt.Sub(read.IssuedAt.Time)).To(BeNumerically("<=", 10*time.Minute), "GitHub takes no longer one")
		})

		It("reads a key in PKCS #8 too, and says when GitHub ends a token before the grant", func() {
			der, err := x509.MarshalPKCS8PrivateKey(appKey)
			Expect(err).NotTo(HaveOccurred())
			text, answer = pemOf("PRIVATE KEY", der), `{"token":"ghs_1","expires_at":"2030-01-01T00:05:00Z"}`
			credential, err := made.Deliver(ctx, job, lease(target(runners), 15*time.Minute))
			Expect(err).NotTo(HaveOccurred())
			Expect(credential.Expires).To(BeTemporally("==", now.Add(5*time.Minute)))
		})

		DescribeTable("asks nobody without an App, a key and limits", func(why string, change func(*access.GitHubApp)) {
			app := runners
			change(&app)
			Expect(made.Deliver(ctx, job, lease(target(app), time.Minute))).Error().To(MatchError(ContainSubstring(why)))
			Expect(request).To(BeNil())
		},
			Entry("an App that nobody described", `"other"`, func(a *access.GitHubApp) { a.Credential = "other" }),
			Entry("no repositories, which would be all", "no repositories", func(a *access.GitHubApp) { a.Repositories = nil }),
			Entry("no permissions, which would be all", "no permissions", func(a *access.GitHubApp) { a.Permissions = nil }),
			Entry("a key that cannot be read", "not bound", func(*access.GitHubApp) { unread = errors.New("KEY is not bound") }),
			Entry("a key that is none", "not an RSA private key", func(*access.GitHubApp) { text = "the-secret-text" }),
		)

		DescribeTable("takes no answer without a token", func(code int, text, why string) {
			status, answer = code, text
			_, err := made.Deliver(ctx, job, lease(target(runners), time.Minute))
			Expect(err).To(MatchError(And(ContainSubstring(why), Not(ContainSubstring("ghs_1")))))
		},
			Entry("a refusal", 422, `{"message":"The permissions requested are not granted to this installation."}`, "422: The permissions requested"),
			Entry("no JSON", 502, "<html>", "502"), Entry("a redirect", 302, "", "302"),
			Entry("no token", 201, `{}`, "lacks a token"), Entry("no end", 201, `{"token":"ghs_1"}`, "lacks a token"))

		It("needs every App whose tokens a role gives away, and each with all its settings", func() {
			role := func(name, app string, modes ...access.Access) access.Role {
				return access.Role{Name: name, Target: target(access.GitHubApp{Credential: app}), Access: modes}
			}
			policies := []access.AccessPolicy{{Spec: access.Spec{Roles: []access.Role{role("runners", "runner-app", access.Install), role("review", "proxied-app", access.RemoteProxy)}}}}
			Expect(made.Check(policies)).To(Succeed())
			policies[0].Spec.Roles = append(policies[0].Spec.Roles, role("deploy", "other", access.Install))
			Expect(made.Check(policies)).To(MatchError(ContainSubstring(`role deploy: the GitHub App "other"`)))
			_, err := delivery.New(delivery.Options{Issuer: &issuer.Issuer{}, Transport: http.DefaultTransport, Apps: map[string]delivery.App{"runner-app": {ClientID: "x"}}})
			Expect(err).To(MatchError(ContainSubstring(`"runner-app"`)))
		})
	})

	It("refuses what it cannot make a credential for", func() {
		target := access.Target{GitHub: &access.GitHub{Team: &access.GitHubTeam{Org: "acme", Team: "support"}}}
		Expect(start().Deliver(ctx, ada, lease(target, time.Minute))).Error().To(MatchError(ContainSubstring("role inventory")))
	})

	It("gives nothing to a person whose email nobody checked", func() {
		unchecked := &identity.Caller{Provider: "google", Subject: "1", Client: "cli", Claims: jwt.MapClaims{"email": "ada@example.com"}}
		Expect(start().Deliver(ctx, unchecked, lease(aws, time.Minute))).Error().To(MatchError(ContainSubstring("verified email")))
		Expect(at).To(BeEmpty())
	})

	Describe("its settings", func() {
		DescribeTable("name clusters by https", func(cluster delivery.Cluster) {
			_, err := delivery.New(delivery.Options{Issuer: &issuer.Issuer{}, Transport: http.DefaultTransport, Clusters: map[string]delivery.Cluster{"staging": cluster}})
			Expect(err).To(MatchError(ContainSubstring(`cluster "staging"`)))
		},
			Entry("in the clear", delivery.Cluster{Server: "http://staging.example.com"}),
			Entry("no host", delivery.Cluster{Server: "https:///x"}),
			Entry("a user", delivery.Cluster{Server: "https://a:b@staging.example.com"}),
			Entry("no certificate", delivery.Cluster{Server: "https://staging.example.com", CA: "x"}),
		)

		It("need an issuer and a way out", func() {
			Expect(delivery.New(delivery.Options{Transport: http.DefaultTransport})).Error().To(HaveOccurred())
			Expect(delivery.New(delivery.Options{Issuer: &issuer.Issuer{}})).Error().To(HaveOccurred())
		})

		It("have every cluster whose credential a role gives away", func() {
			role := func(cluster string, modes ...access.Access) access.Role {
				return access.Role{Name: "r-" + cluster, Target: access.Target{Kubernetes: &access.Kubernetes{Cluster: cluster}}, Access: modes}
			}
			policies := []access.AccessPolicy{{Spec: access.Spec{Roles: []access.Role{role("staging", access.Install), role("proxied", access.LocalProxy)}}}}
			Expect(start().Check(policies)).To(Succeed())
			policies[0].Spec.Roles = append(policies[0].Spec.Roles, role("production", access.LocalProxy, access.Install))
			Expect(start().Check(policies)).To(MatchError(ContainSubstring(`role r-production: cluster "production"`)))
		})
	})

	It("passes on that AWS cannot be reached", func() {
		signer, err := issuer.New(issuer.Options{Address: address, Keys: []*rsa.PrivateKey{key}, Now: func() time.Time { return now }})
		Expect(err).NotTo(HaveOccurred())
		away := errors.New("no route")
		made, err := delivery.New(delivery.Options{Issuer: signer, Transport: transport(func(*http.Request) (*http.Response, error) { return nil, away })})
		Expect(err).NotTo(HaveOccurred())
		Expect(made.Deliver(ctx, ada, lease(aws, time.Minute))).Error().To(MatchError(away))
	})
})
