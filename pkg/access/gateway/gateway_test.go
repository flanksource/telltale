package gateway_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json/jsontext"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/gateway"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/mcp"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func TestGateway(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access gateway")
}

const (
	broker  = "https://access.example.com"
	address = "https://gateway.example.com"
	account = "0123456789abcdef0123456789abcdef"
	secret  = "the-secret"
)

const document = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: engineers}
spec:
  principals: [{provider: google}]
  roles:
    - {name: claude, anthropic: {credential: anthropic, models: ["claude-*"]}, approval: self, maxDuration: 1h, access: [remote-proxy]}
    - {name: gpt, openai: {credential: openai, models: [gpt-5]}, approval: self, maxDuration: 1h, access: [remote-proxy]}
    - {name: invoices, http: {credential: billing, url: "https://billing.example.com/api", methods: [GET, POST], paths: [/v2/invoices/**]}, approval: self, maxDuration: 1h, access: [remote-proxy]}
    - {name: docs, mcp: {url: "https://docs.example.com/mcp", credential: docs, tools: [search]}, approval: self, maxDuration: 1h, access: [remote-proxy]}
    - {name: databases, cloudflare: {credential: cloudflare, account: ` + account + `, permissions: ["d1:read"]}, approval: self, maxDuration: 1h, access: [remote-proxy]}
    - {name: laptop, kubernetes: {cluster: staging, clusterRole: view}, approval: self, maxDuration: 1h, access: [local-proxy]}
`

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

var _ = Describe("the access gateway", func() {
	var (
		ctx      = context.Background()
		signer   *issuer.Issuer
		options  gateway.Options
		policies []access.AccessPolicy
		sent     *http.Request
		body     string
		answers  func() *http.Response
		log      []any
	)
	ada := &identity.Caller{Provider: "google", Subject: "1", Client: "cli", Claims: jwt.MapClaims{"email": "ada@example.com", "email_verified": true, "groups": []any{"engineering"}}}

	load := func(text string) []access.AccessPolicy {
		GinkgoHelper()
		loaded, err := access.Load([]byte(text))
		Expect(err).NotTo(HaveOccurred())
		Expect(access.Validate(loaded)).To(Succeed())
		return loaded
	}
	reply := func(status int, kind, text string) *http.Response {
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {kind}, "Set-Cookie": {"a=b"}}, Body: io.NopCloser(strings.NewReader(text))}
	}

	BeforeEach(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		signer, err = issuer.New(issuer.Options{Address: broker, Keys: []*rsa.PrivateKey{key}})
		Expect(err).NotTo(HaveOccurred())
		published := httptest.NewRecorder()
		signer.ServeHTTP(published, httptest.NewRequest(http.MethodGet, broker+issuer.KeysPath, nil))
		trusted, err := identity.New(identity.Config{Name: "broker", Issuer: broker, Audience: address, JWKS: published.Body.String()}, nil)
		Expect(err).NotTo(HaveOccurred())
		policies, sent, body, log = load(document), nil, "", nil
		answers = func() *http.Response { return reply(200, "application/json", `{"ok":true}`) }
		origins := map[string]string{"anthropic": "https://api.anthropic.com", "openai": "https://api.openai.com", "billing": "https://billing.example.com", "docs": "https://docs.example.com", "cloudflare": "https://api.cloudflare.com"}
		options = gateway.Options{
			Policies: policies, Origins: origins, Log: func(entry any) { log = append(log, entry) },
			Verify: func(_ context.Context, raw string) (*identity.Caller, error) { return trusted.Verify(raw) },
			Credential: func(_ context.Context, name, kind string) (mcp.Header, error) {
				if name == "anthropic" {
					return mcp.Header{Origin: origins[name], Name: "X-Api-Key", Value: secret}, nil
				}
				return mcp.Header{Origin: origins[name], Name: "Authorization", Prefix: "Bearer ", Value: secret}, nil
			},
			Transform: func(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
				return transform.Evaluate(expression, variables)
			},
			Transport: transport(func(r *http.Request) (*http.Response, error) {
				text := []byte{}
				if r.Body != nil {
					var err error
					if text, err = io.ReadAll(r.Body); err != nil {
						return nil, err
					}
				}
				sent, body = r, string(text)
				return answers(), nil
			}),
		}
	})

	// pass is a token of the broker's for a role, as its policies have it now.
	pass := func(name string) string {
		GinkgoHelper()
		at, err := access.NewGateway(signer, address)
		Expect(err).NotTo(HaveOccurred())
		roles := policies[0].Spec.Roles
		role := &roles[slices.IndexFunc(roles, func(role access.Role) bool { return role.Name == name })]
		made, err := access.Issuers{Gateway: at}.Issue(ctx, access.Wanted{Role: role, Access: credential.RemoteProxy, Holder: ada, Until: time.Now().Add(15 * time.Minute)})
		Expect(err).NotTo(HaveOccurred())
		session, err := credential.Read[credential.Session](*made)
		Expect(err).NotTo(HaveOccurred())
		Expect(session.Address).To(Equal(address + "/" + name))
		return session.Token
	}
	ask := func(method, path, token, text string) *httptest.ResponseRecorder {
		GinkgoHelper()
		served, err := gateway.New(options)
		Expect(err).NotTo(HaveOccurred())
		r := httptest.NewRequest(method, address+path, strings.NewReader(text))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Cookie", "mine=1")
		w := httptest.NewRecorder()
		served.ServeHTTP(w, r)
		return w
	}
	check := func() error {
		GinkgoHelper()
		served, err := gateway.New(options)
		Expect(err).NotTo(HaveOccurred())
		return served.Check()
	}
	refused := func(w *httptest.ResponseRecorder, status int, why string) {
		GinkgoHelper()
		Expect(w.Code).To(Equal(status), w.Body.String())
		Expect(w.Body.String()).To(ContainSubstring(why))
		Expect(sent).To(BeNil(), "the upstream was asked")
	}

	It("opens every role that is for it, and leaves the others", func() {
		Expect(check()).To(Succeed())
	})

	Describe("an AI service", func() {
		It("gets the models of the role, with the key that only the gateway has", func() {
			w := ask("POST", "/claude/v1/messages", pass("claude"), `{"model":"claude-opus-5-6","messages":[]}`)
			Expect(w.Code).To(Equal(200), w.Body.String())
			Expect(sent.URL.String()).To(Equal("https://api.anthropic.com/v1/messages"))
			Expect(sent.Header.Get("X-Api-Key")).To(Equal(secret))
			Expect(sent.Header).NotTo(Or(HaveKey("Authorization"), HaveKey("Cookie")))
			Expect(body).To(Equal(`{"model":"claude-opus-5-6","messages":[]}`))
			Expect(w.Header()).NotTo(HaveKey("Set-Cookie"))
			for _, entry := range log {
				Expect(entry).To(And(HaveField("Sub", "1"), HaveField("Role", "claude"), HaveField("Allow", true)))
			}
		})

		It("takes the token as its own tools send a key", func() {
			served, err := gateway.New(options)
			Expect(err).NotTo(HaveOccurred())
			r := httptest.NewRequest("POST", address+"/claude/v1/messages", strings.NewReader(`{"model":"claude-opus-5-6"}`))
			r.Header.Set("X-Api-Key", pass("claude"))
			w := httptest.NewRecorder()
			served.ServeHTTP(w, r)
			Expect(w.Code).To(Equal(200))
			Expect(sent.Header.Get("X-Api-Key")).To(Equal(secret))
		})

		DescribeTable("does not get", func(role, path, text string) {
			refused(ask("POST", path, pass(role), text), http.StatusForbidden, "does not cover this request")
		},
			Entry("another model", "gpt", "/gpt/v1/responses", `{"model":"gpt-5-pro"}`),
			Entry("no model", "claude", "/claude/v1/messages/batches", `{"requests":[{"params":{"model":"claude-opus-5-6"}}]}`),
			Entry("a batch that names an allowed model beside those of its requests", "claude", "/claude/v1/messages/batches", `{"model":"claude-opus-5-6","requests":[{"params":{"model":"other"}}]}`),
			Entry("a model that is there twice", "gpt", "/gpt/v1/responses", `{"model":"gpt-5","model":"other"}`),
			Entry("a model behind one of another case", "gpt", "/gpt/v1/responses", `{"model":"other","Model":"gpt-5"}`),
		)

		It("answers as it comes", func() {
			from, to := io.Pipe()
			answers = func() *http.Response {
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: from}
			}
			served, err := gateway.New(options)
			Expect(err).NotTo(HaveOccurred())
			server := httptest.NewServer(served)
			DeferCleanup(server.Close)
			r, err := http.NewRequest("POST", server.URL+"/claude/v1/messages", strings.NewReader(`{"model":"claude-opus-5-6"}`))
			Expect(err).NotTo(HaveOccurred())
			r.Header.Set("Authorization", "Bearer "+pass("claude"))
			go func() { _, _ = to.Write([]byte("data: 1\n\n")) }()
			response, err := http.DefaultClient.Do(r)
			Expect(err).NotTo(HaveOccurred())
			first := make([]byte, 9)
			_, err = io.ReadFull(response.Body, first)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(first)).To(Equal("data: 1\n\n"))
			Expect(to.Close()).To(Succeed())
			Expect(response.Body.Close()).To(Succeed())
		})
	})

	Describe("an HTTP API", func() {
		It("gets the methods and paths of the role, under its own address", func() {
			Expect(ask("GET", "/invoices/v2/invoices/7?page=2", pass("invoices"), "").Code).To(Equal(200))
			Expect(sent.URL.String()).To(Equal("https://billing.example.com/api/v2/invoices/7?page=2"))
			Expect(sent.Header.Get("Authorization")).To(Equal("Bearer " + secret))
		})

		DescribeTable("does not get", func(method, path string) {
			Expect(ask(method, "/invoices"+path, pass("invoices"), "").Code).To(Equal(http.StatusForbidden))
			Expect(sent).To(BeNil())
		},
			Entry("another method", "DELETE", "/v2/invoices/7"),
			Entry("another path", "GET", "/v2/customers"),
			Entry("a path that leads out", "GET", "/v2/invoices/../customers"),
			Entry("one that is escaped", "GET", "/v2/invoices/%2e%2e/customers"),
		)

		It("is not told of its own refusal of the gateway's key as if it were the caller's", func() {
			answers = func() *http.Response { return reply(401, "text/plain", "who?") }
			w := ask("GET", "/invoices/v2/invoices/7", pass("invoices"), "")
			Expect(w.Code).To(Equal(http.StatusBadGateway))
			Expect(w.Body.String()).To(ContainSubstring("refused the gateway's own credential"))
		})
	})

	Describe("an MCP server", func() {
		call := func(tool string) string {
			return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":{}}}`
		}

		It("gets calls of the tools of the role alone", func() {
			answers = func() *http.Response { return reply(200, "application/json", `{"jsonrpc":"2.0","id":1,"result":{}}`) }
			Expect(ask("POST", "/docs/mcp", pass("docs"), call("search")).Body.String()).To(ContainSubstring(`"result"`))
			Expect(sent.URL.String()).To(Equal("https://docs.example.com/mcp"))
			Expect(sent.Header.Get("Authorization")).To(Equal("Bearer " + secret))
			sent = nil
			refused(ask("POST", "/docs/mcp", pass("docs"), call("delete")), http.StatusOK, "no policy permits this caller to call delete")
			refused(ask("POST", "/docs/mcp", pass("docs"), call("connect")), http.StatusOK, "a tool called connect")
		})
	})

	Describe("Cloudflare", func() {
		It("gets the permissions of the role in its account", func() {
			Expect(ask("GET", "/databases/client/v4/accounts/"+account+"/d1/database", pass("databases"), "").Code).To(Equal(200))
			Expect(sent.URL.Path).To(Equal("/client/v4/accounts/" + account + "/d1/database"))
			Expect(sent.Header.Get("Authorization")).To(Equal("Bearer " + secret))
			sent = nil
			refused(ask("POST", "/databases/client/v4/accounts/"+account+"/d1/database", pass("databases"), `{"name":"x"}`), http.StatusForbidden, "may not")
			other := strings.Repeat("f", 32)
			Expect(ask("GET", "/databases/client/v4/accounts/"+other+"/d1/database", pass("databases"), "").Code).To(Equal(http.StatusForbidden))
			Expect(sent).To(BeNil())
		})
	})

	Describe("rules", func() {
		with := func(every, own string) {
			GinkgoHelper()
			text := strings.Replace(document, "spec:\n", "spec:\n  policy: '"+every+"'\n", 1)
			if own != "" {
				text = strings.Replace(text, "{name: invoices,", "{name: invoices, policy: '"+own+"',", 1)
			}
			text = strings.Replace(text, "access: [local-proxy]}", "access: [local-proxy]}", 1)
			policies = load(text)
			options.Policies = policies
		}
		const open = `@id("open") permit (principal, action, resource);`

		It("of the policy cannot be undone by a permit of the role", func() {
			with(`@id("reads") permit (principal, action in Action::"read", resource);`, open)
			Expect(ask("GET", "/invoices/v2/invoices/7", pass("invoices"), "").Code).To(Equal(200))
			sent = nil
			refused(ask("POST", "/invoices/v2/invoices/7", pass("invoices"), ""), http.StatusForbidden, "not permitted")
			with(`@id("closed") forbid (principal, action == Action::"http:POST", resource);`, open)
			refused(ask("POST", "/invoices/v2/invoices/7", pass("invoices"), ""), http.StatusForbidden, "engineers/closed")
		})

		It("of the deployment hold too, and know the person who came to the broker", func() {
			var err error
			options.Deployment, err = cedar.Load("policy.cedar", []byte(`@id("not-ada") forbid (principal, action, resource) when { principal.email == "ada@example.com" && principal.groups.contains("engineering") };`))
			Expect(err).NotTo(HaveOccurred())
			refused(ask("GET", "/invoices/v2/invoices/7", pass("invoices"), ""), http.StatusForbidden, "not-ada")
		})

		It("on grants alone leave requests as they are, and a role never reaches past itself", func() {
			with(`@id("short") permit (principal, action == Action::"access:request", resource);`, open)
			Expect(ask("GET", "/invoices/v2/invoices/7", pass("invoices"), "").Code).To(Equal(200))
			sent = nil
			Expect(ask("DELETE", "/invoices/v2/invoices/7", pass("invoices"), "").Code).To(Equal(http.StatusForbidden))
		})

		It("name Cloudflare's actions and a server's tools by their target", func() {
			with(`@id("no-d1") forbid (principal, action in Action::"cloudflare:d1:read", resource); @id("no-search") forbid (principal, action == Action::"mcp:search", resource);`, "")
			refused(ask("GET", "/databases/client/v4/accounts/"+account+"/d1/database", pass("databases"), ""), http.StatusForbidden, "may not")
			refused(ask("POST", "/docs/mcp", pass("docs"), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":{}}}`), http.StatusOK, "no policy permits")
		})
	})

	Describe("transforms", func() {
		It("of the policy and then of the role change a request, and get the role", func() {
			text := strings.Replace(document, "{name: invoices,", `{name: invoices, transform: {request: 'request.merge({"query": request.query.merge({"by": [role.name]})})'},`, 1)
			policies = load(text)
			options.Policies = policies
			Expect(ask("GET", "/invoices/v2/invoices/7", pass("invoices"), "").Code).To(Equal(200))
			Expect(sent.URL.RawQuery).To(Equal("by=invoices"))
			options.Transform = nil
			Expect(check()).To(MatchError(ContainSubstring("role invoices: it has transforms")))
		})

		It("that this gateway would have to leave out keep it from starting", func() {
			options.Policies = load(strings.Replace(document, "spec:\n", "spec:\n  transform: {request: request}\n", 1) + "\n")
			Expect(check()).To(MatchError(And(ContainSubstring("role docs: spec.transform.request and response cannot reach an MCP server"), Not(ContainSubstring("role invoices")))))
		})
	})

	Describe("a token", func() {
		It("opens its own role alone", func() {
			refused(ask("GET", "/invoices/v2/invoices/7", pass("claude"), ""), http.StatusForbidden, "the token is for the role claude")
		})

		It("opens nothing once its role is another", func() {
			before := pass("invoices")
			options.Policies = load(strings.Replace(document, "/v2/invoices/**", "/**", 1))
			refused(ask("GET", "/invoices/v2/invoices/7", before, ""), http.StatusForbidden, "is another here than the broker granted")
		})

		DescribeTable("is refused", func(make func() string, why string) {
			refused(ask("GET", "/invoices/v2/invoices/7", make(), ""), http.StatusUnauthorized, why)
		},
			Entry("where it is none", func() string { return "x" }, "not accepted"),
			Entry("for another audience", func() string {
				signed, err := signer.Sign(issuer.Token{Subject: "role:invoices:ada@example.com", Audience: "https://elsewhere.example.com", Until: time.Now().Add(time.Minute), Claims: map[string]any{access.PassClaim: access.Pass{Role: "invoices", Digest: "x", Issuer: "google", Subject: "1"}}})
				Expect(err).NotTo(HaveOccurred())
				return signed
			}, "not accepted"),
			Entry("without a role, though the broker signed it", func() string {
				signed, err := signer.Sign(issuer.Token{Subject: "role:invoices:ada@example.com", Audience: address, Until: time.Now().Add(time.Minute)})
				Expect(err).NotTo(HaveOccurred())
				return signed
			}, "not one for a role"),
		)

		It("is of no use to a web page", func() {
			served, err := gateway.New(options)
			Expect(err).NotTo(HaveOccurred())
			r := httptest.NewRequest("GET", address+"/invoices/v2/invoices/7", nil)
			r.Header.Set("Authorization", "Bearer "+pass("invoices"))
			r.Header.Set("Origin", "https://evil.example.com")
			w := httptest.NewRecorder()
			served.ServeHTTP(w, r)
			refused(w, http.StatusForbidden, "web pages")
		})
	})

	Describe("a credential", func() {
		It("has to be there as the gateway starts, for each role that it opens", func() {
			delete(options.Origins, "billing")
			Expect(check()).To(MatchError("role invoices: CREDENTIALS does not have billing"))
		})

		It("goes nowhere but to its own origin, and is not told when it cannot be read", func() {
			for _, given := range []func() (mcp.Header, error){
				func() (mcp.Header, error) {
					return mcp.Header{Origin: "https://other.example.com", Name: "Authorization", Value: secret}, nil
				},
				func() (mcp.Header, error) { return mcp.Header{}, errors.New("the vault is away") },
				func() (mcp.Header, error) {
					return mcp.Header{Origin: "https://billing.example.com", Name: "Authorization"}, nil
				},
			} {
				options.Credential = func(context.Context, string, string) (mcp.Header, error) { return given() }
				w := ask("GET", "/invoices/v2/invoices/7", pass("invoices"), "")
				refused(w, http.StatusBadGateway, "no working credential")
				Expect(w.Body.String()).NotTo(Or(ContainSubstring("vault"), ContainSubstring(secret)))
			}
		})
	})
})
