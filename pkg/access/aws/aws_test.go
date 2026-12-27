package aws_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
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

	"github.com/flanksource/telltale/pkg/access/aws"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

func TestAWS(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access to AWS")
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

var _ = Describe("a session of an IAM role", func() {
	var (
		ctx    = context.Background()
		now    = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
		key    *rsa.PrivateKey
		at     string
		by     time.Time // when the request gives up
		form   url.Values
		status int
		answer string
		away   error
		issues aws.Issuer
	)
	ada := &identity.Caller{Provider: "google", Subject: "1", Client: "cli", Claims: jwt.MapClaims{"email": "Ada@example.com", "email_verified": true}}
	job := &identity.Caller{Provider: "github", Subject: "repo:acme/app:ref:refs/heads/main" + strings.Repeat("x", 80)}
	role := func() *aws.Role {
		return &aws.Role{Role: "arn:aws:iam::123456789012:role/staging-inventory", Region: "eu-west-1"}
	}
	lease := func(role *aws.Role, holder *identity.Caller, lasting time.Duration) credential.Lease {
		return credential.Lease{Name: "inventory", Role: role, Caller: holder, Until: now.Add(lasting)}
	}

	BeforeEach(func() {
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		at, form, status, answer, away = "", nil, http.StatusOK, assumed, nil
		signer, err := issuer.New(issuer.Options{Address: address, Keys: []*rsa.PrivateKey{key}, Now: func() time.Time { return now }})
		Expect(err).NotTo(HaveOccurred())
		issues = aws.Issuer{Signer: signer, Transport: transport(func(r *http.Request) (*http.Response, error) {
			at = r.URL.String()
			by, _ = r.Context().Deadline()
			Expect(r.ParseForm()).To(Succeed())
			form = r.PostForm
			return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(answer)), Request: r}, away
		})}
	})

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

	It("is asked for by the broker itself, in the name of who holds the grant", func() {
		made, err := issues.Issue(ctx, lease(role(), ada, 15*time.Minute))
		Expect(err).NotTo(HaveOccurred())
		Expect(made).To(And(HaveField("Role", "inventory"), HaveField("Type", "aws"), HaveField("Expires", now.Add(15*time.Minute))))
		Expect(string(made.Data)).To(MatchJSON(`{"accessKeyId":"ASIAEXAMPLE","secretAccessKey":"the-secret","sessionToken":"the-session","region":"eu-west-1"}`))
		Expect(at).To(Equal("https://sts.eu-west-1.amazonaws.com/"))
		Expect(by).To(BeTemporally("~", time.Now().Add(8*time.Second), 3*time.Second), "AWS may never answer")
		Expect(claims(form.Get("WebIdentityToken"))).To(And(HaveKeyWithValue("sub", "role:inventory:ada@example.com"), HaveKeyWithValue("aud", "sts.amazonaws.com"), HaveKeyWithValue("iss", address)))
		form.Del("WebIdentityToken")
		form.Del("Policy")
		Expect(form).To(Equal(url.Values{"Action": {"AssumeRoleWithWebIdentity"}, "Version": {"2011-06-15"}, "RoleArn": {role().Role}, "RoleSessionName": {"ada@example.com"}, "DurationSeconds": {"900"}}))
	})

	It("is ended by AWS with its grant, which can be before the shortest that AWS knows", func() {
		made, err := issues.Issue(ctx, lease(role(), ada, 4*time.Minute))
		Expect(err).NotTo(HaveOccurred())
		Expect(made.Expires).To(Equal(now.Add(4 * time.Minute)))
		Expect(statements()).To(Equal([]map[string]any{{"Effect": "Allow", "Action": "*", "Resource": "*"}, over("2030-01-01T00:04:00Z")}))
	})

	DescribeTable("keeps the session policy of the role", func(statement string) {
		narrow := role()
		narrow.SessionPolicy = `{"Version":"2012-10-17","Statement":` + statement + `}`
		_, err := issues.Issue(ctx, lease(narrow, ada, 15*time.Minute))
		Expect(err).NotTo(HaveOccurred())
		Expect(statements()).To(Equal([]map[string]any{{"Effect": "Allow", "Action": "ec2:DescribeInstances", "Resource": "*"}, over("2030-01-01T00:15:00Z")}))
		Expect(form.Get("Policy")).To(ContainSubstring(`"Version":"2012-10-17"`))
	},
		Entry("with a list", `[{"Effect":"Allow","Action":"ec2:DescribeInstances","Resource":"*"}]`),
		Entry("with one statement", `{"Effect":"Allow","Action":"ec2:DescribeInstances","Resource":"*"}`),
	)

	DescribeTable("is not asked for where the role is not one to assume", func(why string, change func(*aws.Role)) {
		wrong := role()
		change(wrong)
		_, err := issues.Issue(ctx, lease(wrong, ada, 15*time.Minute))
		Expect(err).To(MatchError(ContainSubstring(why)))
		Expect(at).To(BeEmpty())
	},
		Entry("a session policy that allows nothing", "Statement", func(r *aws.Role) { r.SessionPolicy = `{"Version":"2012-10-17"}` }),
		Entry("a session policy that is a list", "sessionPolicy", func(r *aws.Role) { r.SessionPolicy = `[]` }),
		Entry("a region that is another host", "region", func(r *aws.Role) { r.Region = "evil.example.com/x" }),
		Entry("a partition on another network", "partition", func(r *aws.Role) { r.Role = "arn:aws-iso:iam::123456789012:role/x" }),
		Entry("no ARN", "not the ARN", func(r *aws.Role) { r.Role = "admin" }),
	)

	It("is refused as the broker starts, where it is of a partition on another network", func() {
		Expect(issues.Check(role())).To(Succeed())
		Expect(issues.Check(&aws.Role{Role: "arn:aws-iso:iam::123456789012:role/x"})).To(MatchError(ContainSubstring("partition")))
	})

	It("finds China's endpoint, and names a job within what AWS takes", func() {
		china := &aws.Role{Role: "arn:aws-cn:iam::123456789012:role/x", Region: "cn-north-1"}
		_, err := issues.Issue(ctx, lease(china, job, 15*time.Minute))
		Expect(err).NotTo(HaveOccurred())
		Expect(at).To(Equal("https://sts.cn-north-1.amazonaws.com.cn/"))
		Expect(form.Get("RoleSessionName")).To(And(MatchRegexp(`^repo-acme-app-ref-refs-heads-mainx+$`), HaveLen(64)))
		Expect(claims(form.Get("WebIdentityToken"))["sub"]).To(HavePrefix("workload:inventory:github/repo:acme/app"))
	})

	It("says why AWS refused, and nothing that it sent", func() {
		status, answer = http.StatusForbidden, refusal
		_, err := issues.Issue(ctx, lease(role(), ada, 15*time.Minute))
		Expect(err).To(MatchError(And(ContainSubstring("AccessDenied: Not authorized to perform sts:AssumeRoleWithWebIdentity"), Not(ContainSubstring(form.Get("WebIdentityToken"))))))
	})

	DescribeTable("needs an answer with a credential", func(code int, text string) {
		status, answer = code, text
		Expect(issues.Issue(ctx, lease(role(), ada, 15*time.Minute))).Error().To(HaveOccurred())
	},
		Entry("no XML", 502, "<html>"), Entry("an empty one", 200, "<AssumeRoleWithWebIdentityResponse/>"), Entry("a success that is not", 302, assumed))

	It("passes on that AWS cannot be reached", func() {
		away = errors.New("no route")
		Expect(issues.Issue(ctx, lease(role(), ada, time.Minute))).Error().To(MatchError(away))
	})

	It("is not for a person whose email nobody checked", func() {
		unchecked := &identity.Caller{Provider: "google", Subject: "1", Client: "cli", Claims: jwt.MapClaims{"email": "ada@example.com"}}
		Expect(issues.Issue(ctx, lease(role(), unchecked, time.Minute))).Error().To(MatchError(ContainSubstring("verified email")))
		Expect(at).To(BeEmpty())
	})
})
