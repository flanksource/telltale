package gateway_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"maps"
	"math/big"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/gateway"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func TestGateway(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Cloudflare gateway")
}

const (
	account  = "0123456789abcdef0123456789abcdef"
	accounts = "/client/v4/accounts/" + account
	audience = "https://gateway.example.com"
	testdata = "../cedar/testdata/"
)

var job = jwt.MapClaims{
	"sub": "repo:acme/app:environment:production", "repository": "acme/app", "repository_owner_id": "1", "repository_id": "10",
	"ref": "refs/heads/main", "environment": "production", "event_name": "workflow_dispatch",
	"workflow_ref": "acme/app/.github/workflows/deploy.yml@refs/heads/main",
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type sent struct{ request, authorization, body string }

type stored struct {
	key, text, kind string
	size            int64
}

type bucket struct {
	files *[]stored
	err   error
}

func (b bucket) Put(_ context.Context, key string, file io.Reader, size int64, header http.Header) error {
	text, err := io.ReadAll(file)
	*b.files = append(*b.files, stored{key, string(text), header.Get("Content-Type"), size})
	return errors.Join(err, b.err)
}

type unread struct{ bytes int }

func (u *unread) Read(p []byte) (int, error) { u.bytes += len(p); return len(p), nil }

var _ = Describe("Gateway", func() {
	var (
		key, other *rsa.PrivateKey
		issuer     *httptest.Server
		reached    []sent
		log        []gateway.Entry
		files      []stored
		options    gateway.Options
		cloud      func(*http.Request) (*http.Response, error)
	)

	BeforeEach(func() {
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		other, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		issuer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			number := base64.RawURLEncoding.EncodeToString
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{
				"kty": "RSA", "kid": "k", "use": "sig", "n": number(key.N.Bytes()), "e": number(big.NewInt(int64(key.E)).Bytes()),
			}}})
		}))
		DeferCleanup(issuer.Close)
		document, err := os.ReadFile(testdata + "policy.cedar")
		Expect(err).NotTo(HaveOccurred())
		policies, err := cedar.Load("policy.cedar", document)
		Expect(err).NotTo(HaveOccurred())
		registry, err := identity.NewRegistry([]identity.Config{{
			Issuer: issuer.URL, Audience: audience, JWKS: issuer.URL + "/jwks", Require: map[string]string{"repository_owner_id": "1"},
		}}, issuer.Client().Transport)
		Expect(err).NotTo(HaveOccurred())

		reached, log, files = nil, nil, nil
		cloud = func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}, "Set-Cookie": {"a=b"}}, Body: io.NopCloser(strings.NewReader(`{"success":true}`))}, nil
		}
		options = gateway.Options{
			Account: account, Policies: policies, Verify: registry.Verify,
			Token: func() (string, error) { return "the-real-token\n", nil },
			Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
				var body []byte
				if r.Body != nil {
					if body, err = io.ReadAll(r.Body); err != nil {
						return nil, err
					}
				}
				reached = append(reached, sent{r.Method + " " + r.URL.String(), r.Header.Get("Authorization"), string(body)})
				return cloud(r)
			}),
			Log: func(entry gateway.Entry) { log = append(log, entry) },
		}
	})

	sign := func(changes jwt.MapClaims, with *rsa.PrivateKey) string {
		claims := jwt.MapClaims{"iss": issuer.URL, "aud": audience, "exp": time.Now().Add(5 * time.Minute).Unix()}
		maps.Copy(claims, job)
		maps.Copy(claims, changes)
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = "k"
		signed, err := token.SignedString(with)
		Expect(err).NotTo(HaveOccurred())
		return signed
	}
	call := func(method, target string, body io.Reader, token string, header ...string) *httptest.ResponseRecorder {
		handler, err := gateway.New(options)
		Expect(err).NotTo(HaveOccurred())
		r := httptest.NewRequest(method, audience+target, body)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		for i := 0; i < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	reason := func(w *httptest.ResponseRecorder) string {
		var answer struct{ Errors []struct{ Message string } }
		Expect(json.Unmarshal(w.Body.Bytes(), &answer)).To(Succeed())
		Expect(answer.Errors).To(HaveLen(1))
		return answer.Errors[0].Message
	}

	It("passes on everything Wrangler was recorded sending, with the real token", func() {
		recorded, err := os.ReadFile(testdata + "wrangler.json")
		Expect(err).NotTo(HaveOccurred())
		var requests []struct {
			Method, Target string
			Body           json.RawMessage
		}
		Expect(json.Unmarshal(recorded, &requests)).To(Succeed())
		for _, request := range requests {
			var body io.Reader
			kind := "application/json"
			switch {
			case strings.Contains(string(request.Body), `"bindings"`):
				var form bytes.Buffer
				writer := multipart.NewWriter(&form)
				Expect(writer.WriteField("metadata", string(request.Body))).To(Succeed())
				module, err := writer.CreateFormFile("index.js", "index.js")
				Expect(err).NotTo(HaveOccurred())
				_, _ = io.WriteString(module, "export default {}")
				Expect(writer.Close()).To(Succeed())
				body, kind = &form, writer.FormDataContentType()
			case string(request.Body) != "null":
				body = bytes.NewReader(request.Body)
			case request.Method == http.MethodPut:
				body = strings.NewReader("a file")
			}
			w := call(request.Method, request.Target, body, sign(nil, key), "Content-Type", kind)
			Expect(w.Code).To(Equal(200), "%s %s: %s", request.Method, request.Target, w.Body)
			last := reached[len(reached)-1]
			Expect(last.request).To(HavePrefix(request.Method + " https://api.cloudflare.com" + strings.Split(request.Target, "?")[0]))
			Expect(last.authorization).To(Equal("Bearer the-real-token"))
		}
		Expect(reached).To(HaveLen(len(requests)))
	})

	Describe("with a transform", func() {
		const query = accounts + "/d1/database/8dd73741-d5a8-491d-b9ab-7dd272b89cb8/query"
		using := func(request, response string) {
			options.Transform = &policy.HTTPTransform{Request: request, Response: response}
			options.Evaluate = func(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
				return transform.Evaluate(expression, variables)
			}
		}

		It("decides on what it makes, and answers with what it makes of the response", func() {
			using(`request.toJSON().contains("eyJ") ? test.Fail(["it sees the token"]) : request.merge({"body": {"sql": request.body.sql + " LIMIT 5"}})`,
				`response.merge({"body": response.body.merge({"by": caller.subject})})`)
			w := call("POST", query, strings.NewReader(`{"sql":"SELECT 1"}`), sign(nil, key), "Content-Type", "application/json")
			Expect(w.Code).To(Equal(200), w.Body.String())
			Expect(w.Body.String()).To(MatchJSON(`{"success":true,"by":"repo:acme/app:environment:production"}`))
			Expect(reached).To(Equal([]sent{{"POST https://api.cloudflare.com" + query, "Bearer the-real-token", `{"sql":"SELECT 1 LIMIT 5"}`}}))

			using(`request.merge({"path": request.path.replace("8dd73741-d5a8-491d-b9ab-7dd272b89cb8", "other")})`, "")
			w = call("POST", query, strings.NewReader(`{"sql":"SELECT 1"}`), sign(nil, key), "Content-Type", "application/json")
			Expect(w.Code).To(Equal(403))
			Expect(reason(w)).To(ContainSubstring("may not d1:query D1Database other"))
		})

		It("lets nothing pass when it fails, and logs why without quoting anything", func() {
			using(`test.Fail([request.body.sql])`, "")
			w := call("POST", query, strings.NewReader(`{"sql":"SELECT secret"}`), sign(nil, key), "Content-Type", "application/json")
			Expect(w.Code).To(Equal(403))
			Expect(reason(w)).To(Equal("telltale gateway: the gateway does not let this request through"))
			Expect(log[0].Reason).To(And(ContainSubstring("the request transform of the gateway"), Not(ContainSubstring("SELECT"))))
			Expect(reached).To(BeEmpty())

			using("", `response.merge({"body": response.body.missing})`)
			w = call("POST", query, strings.NewReader(`{"sql":"SELECT 1"}`), sign(nil, key), "Content-Type", "application/json")
			Expect(w.Code).To(Equal(502))
			Expect(reason(w)).To(ContainSubstring("Cloudflare may have done it"))
			Expect(log[2].Reason).To(ContainSubstring("the response transform of the gateway"))
		})

		It("leaves an upload as it is", func() {
			using(`request`, `response`)
			w := call("PUT", accounts+"/r2/buckets/files/objects/releases/v1/a", strings.NewReader("\x00file"), sign(nil, key), "Content-Type", "application/octet-stream")
			Expect(w.Code).To(Equal(200), w.Body.String())
			Expect(reached[0].body).To(Equal("\x00file"))
		})

		It("must be one for HTTP, with something to evaluate it", func() {
			using("request", "")
			options.Evaluate = nil
			_, err := gateway.New(options)
			Expect(err).To(MatchError(ContainSubstring("nothing here can evaluate")))
			using("", "")
			_, err = gateway.New(options)
			Expect(err).To(MatchError(ContainSubstring("neither request nor response")))
		})
	})

	DescribeTable("refuses a token",
		func(changes jwt.MapClaims, why string) {
			w := call("GET", accounts+"/workers/services/app", nil, sign(changes, key))
			Expect(w.Code).To(Equal(401))
			Expect(reason(w)).To(ContainSubstring(why))
			Expect(reached).To(BeEmpty())
		},
		Entry("for someone else", jwt.MapClaims{"aud": "https://github.com/acme"}, "audience"),
		Entry("from another issuer", jwt.MapClaims{"iss": "https://evil.example.com"}, "issuer"),
		Entry("that expired", jwt.MapClaims{"exp": 1}, "expired"),
		Entry("of another organization", jwt.MapClaims{"repository_owner_id": "2"}, "repository_owner_id"),
	)

	It("refuses a forged signature, an unsigned token and no token", func() {
		unsigned, err := jwt.NewWithClaims(jwt.SigningMethodNone, job).SignedString(jwt.UnsafeAllowNoneSignatureType)
		Expect(err).NotTo(HaveOccurred())
		for _, token := range []string{sign(nil, other), unsigned, "the-real-token", ""} {
			Expect(call("GET", accounts+"/workers/services/app", nil, token).Code).To(Equal(401))
		}
		Expect(reached).To(BeEmpty())
	})

	It("reads nothing from a stranger", func() {
		body := &unread{}
		w := call("POST", accounts+"/d1/database/x/query", body, sign(jwt.MapClaims{"repository_owner_id": "2"}, key))
		Expect(w.Code).To(Equal(401))
		Expect(body.bytes).To(BeZero())
	})

	It("takes in a verified caller's refused upload, so the reason arrives", func() {
		body := strings.NewReader(strings.Repeat("a", 5<<20))
		Expect(call("PUT", accounts+"/r2/buckets/other/objects/releases/a", body, sign(nil, key)).Code).To(Equal(403))
		Expect(body.Len()).To(BeZero())

		endless := &unread{}
		Expect(call("PUT", accounts+"/r2/buckets/other/objects/releases/a", endless, sign(nil, key), "Content-Length", "1").Code).To(BeNumerically(">=", 400))
		Expect(endless.bytes).To(BeNumerically("<", 40<<20))
	})

	It("says why it refused, and logs it without the token or the body", func() {
		w := call("POST", accounts+"/d1/database/other/query", strings.NewReader(`{"sql":"SELECT secret"}`), sign(nil, key))
		Expect(w.Code).To(Equal(403))
		Expect(reason(w)).To(Equal("telltale gateway: repo:acme/app:environment:production may not d1:query D1Database other"))
		Expect(log).To(HaveLen(1))
		Expect(log[0].Allow).To(BeFalse())
		Expect(log[0].Caller).To(HaveKeyWithValue("repository", "acme/app"))
		line, _ := json.Marshal(log)
		Expect(string(line)).NotTo(MatchRegexp(`Bearer|eyJ|SELECT`))
		Expect(reached).To(BeEmpty())
	})

	It("logs an allowed request before it is sent, and what came of it after", func() {
		cloud = func(*http.Request) (*http.Response, error) {
			Expect(log).To(HaveLen(1))
			Expect(log[0].Event).To(Equal("decision"))
			Expect(log[0].Allow).To(BeTrue())
			return nil, errors.New("connection reset")
		}
		w := call("GET", accounts+"/workers/services/app", nil, sign(nil, key))
		Expect(w.Code).To(Equal(502))
		Expect(reason(w)).To(ContainSubstring("may or may not"))
		Expect(log).To(HaveLen(2))
		Expect(log[1].Event).To(Equal("result"))
		Expect(log[1].Allow).To(BeTrue())
		Expect(log[1].Reason).To(ContainSubstring("outcome unknown: connection reset"))
	})

	It("relays a status and its body, and no other header", func() {
		cloud = func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 404, Header: http.Header{"Content-Type": {"application/json"}, "Set-Cookie": {"a=b"}, "Location": {"x"}}, Body: io.NopCloser(strings.NewReader(`{"errors":[]}`))}, nil
		}
		w := call("GET", accounts+"/workers/services/app", nil, sign(nil, key))
		Expect(w.Code).To(Equal(404))
		Expect(w.Header()).To(Equal(http.Header{"Content-Type": {"application/json"}}))
		Expect(w.Body.String()).To(Equal(`{"errors":[]}`))
	})

	It("does nothing without the real token", func() {
		options.Token = func() (string, error) { return "", errors.New("no such secret") }
		w := call("GET", accounts+"/workers/services/app", nil, sign(nil, key))
		Expect(w.Code).To(Equal(502))
		Expect(reason(w)).To(ContainSubstring("nothing was changed"))
		Expect(log[1].Reason).To(Equal("not sent: read the Cloudflare token: no such secret"))
		Expect(reached).To(BeEmpty())
	})

	Describe("with a policy that goes by the names of databases", func() {
		const (
			database = "8dd73741-d5a8-491d-b9ab-7dd272b89cb8"
			lookup   = "GET https://api.cloudflare.com" + accounts + "/d1/database/" + database
		)
		var found string
		var status int

		BeforeEach(func() {
			var err error
			options.Policies, err = cedar.Load("policy.cedar", []byte(`
@id("database") permit (principal, action in Action::"d1:write", resource in D1DatabaseName::"shop");
@id("secret") permit (principal, action == Action::"workers:scripts:secrets:put", resource);`))
			Expect(err).NotTo(HaveOccurred())
			found, status = `{"success":true,"result":{"uuid":"`+database+`","name":"shop"}}`, 200
			cloud = func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(found))}, nil
			}
		})
		query := func() *httptest.ResponseRecorder {
			return call("POST", accounts+"/d1/database/"+database+"/query", strings.NewReader(`{"sql":"SELECT 1"}`), sign(nil, key))
		}

		It("looks up what a database is called", func() {
			Expect(query().Code).To(Equal(200))
			Expect(reached).To(HaveLen(2))
			Expect(reached[0]).To(Equal(sent{lookup, "Bearer the-real-token", ""}))
			Expect(log[0].Access.Databases).To(Equal(map[string]string{database: "shop"}))

			found = `{"result":{"uuid":"` + database + `","name":"billing"}}`
			w := query()
			Expect(w.Code).To(Equal(403))
			Expect(reason(w)).To(ContainSubstring("may not d1:query D1Database " + database + " (billing)"))
			Expect(reached).To(HaveLen(3))
		})

		It("creates one by its name, with nothing to look up", func() {
			Expect(call("POST", accounts+"/d1/database", strings.NewReader(`{"name":"shop"}`), sign(nil, key)).Code).To(Equal(200))
			Expect(reached).To(Equal([]sent{{"POST https://api.cloudflare.com" + accounts + "/d1/database", "Bearer the-real-token", `{"name":"shop"}`}}))
			Expect(call("POST", accounts+"/d1/database", strings.NewReader(`{"name":"billing"}`), sign(nil, key)).Code).To(Equal(403))
			Expect(reached).To(HaveLen(1))
		})

		It("refuses when it cannot tell", func() {
			status = 404
			Expect(query().Code).To(Equal(403))
			status = 500
			Expect(query().Code).To(Equal(502))
			Expect(log[1].Reason).To(ContainSubstring("status 500"))
			status, found = 200, `{"result":{"uuid":"another","name":"shop"}}`
			Expect(query().Code).To(Equal(502))
			for _, request := range reached {
				Expect(request.request).To(Equal(lookup))
			}
		})

		It("never logs a secret, nor quotes one", func() {
			target := accounts + "/workers/scripts/shop/secrets"
			Expect(call("PUT", target, strings.NewReader(`{"name":"KEY","text":"hush","type":"secret_text"}`), sign(nil, key)).Code).To(Equal(200))
			Expect(reached[0].body).To(ContainSubstring("hush"))
			answers := ""
			for _, body := range []string{`{"name":"KEY","text":"hush"`, `{"text":"hush","hush.a":{}}`, `{"text":"hush"} hush`} {
				answers += call("PUT", target, strings.NewReader(body), sign(nil, key)).Body.String()
			}
			answers += call("DELETE", target+"/KEY", strings.NewReader(`{"text":"hush"}`), sign(nil, key)).Body.String()
			line, _ := json.Marshal(log)
			Expect(strings.ReplaceAll(string(line)+answers, "hush.a", "")).NotTo(ContainSubstring("hush"))
			Expect(reached).To(HaveLen(1))
		})
	})

	It("is not changed through itself, whatever the policy allows", func() {
		var err error
		options.Policies, err = cedar.Load("policy.cedar", []byte(`@id("all") permit (principal, action in [Action::"workers:scripts:read", Action::"workers:scripts:write", Action::"workers:routes:write"], resource);`))
		Expect(err).NotTo(HaveOccurred())
		options.Worker = "gateway"
		for _, r := range [][3]string{
			{"PUT", accounts + "/workers/scripts/gateway/secrets", `{"name":"KEY","text":"x","type":"secret_text"}`},
			{"DELETE", accounts + "/workers/scripts/gateway", ""},
			{"POST", accounts + "/workers/scripts/gateway/deployments", `{"strategy":"percentage","versions":[]}`},
			{"PUT", accounts + "/workers/domains", `{"hostname":"a.example.com","service":"gateway"}`},
			{"POST", "/client/v4/zones/z/workers/routes", `{"pattern":"a.example.com/*","script":"gateway"}`},
		} {
			w := call(r[0], r[1], strings.NewReader(r[2]), sign(nil, key))
			Expect(w.Code).To(Equal(403), r[1])
			Expect(reason(w)).To(ContainSubstring("would change this gateway"))
		}
		Expect(reached).To(BeEmpty())
		Expect(call("GET", accounts+"/workers/scripts/gateway/settings", nil, sign(nil, key)).Code).To(Equal(200))
		Expect(call("DELETE", accounts+"/workers/scripts/app", nil, sign(nil, key)).Code).To(Equal(200))
	})

	It("does not start with a rule that permits everything", func() {
		var err error
		options.Policies, err = cedar.Load("policy.cedar", []byte(`@id("all") permit (principal, action, resource);`))
		Expect(err).NotTo(HaveOccurred())
		_, err = gateway.New(options)
		Expect(err).To(MatchError(ContainSubstring(`"all" permits every action`)))
	})

	Describe("a bucket attached to it", func() {
		BeforeEach(func() { options.Buckets = map[string]cloudflare.Bucket{"files": bucket{files: &files}} })

		It("takes a file without the real token", func() {
			w := call("PUT", accounts+"/r2/buckets/files/objects/releases/v1/a.txt", strings.NewReader("hello"), sign(nil, key), "Content-Type", "text/plain")
			Expect(w.Code).To(Equal(200))
			Expect(files).To(Equal([]stored{{"releases/v1/a.txt", "hello", "text/plain", 5}}))
			Expect(reached).To(BeEmpty())
		})

		It("is found by Wrangler", func() {
			w := call("GET", accounts+"/r2/buckets/files", nil, sign(nil, key))
			Expect(w.Body.String()).To(ContainSubstring(`"result":{"name":"files"}`))
			Expect(reached).To(BeEmpty())
		})

		It("is still behind the policy", func() {
			for _, path := range []string{"files/objects/private/a", "other/objects/releases/a", "constructor"} {
				method := "PUT"
				if path == "constructor" {
					method = "GET"
				}
				Expect(call(method, accounts+"/r2/buckets/"+path, strings.NewReader(""), sign(nil, key)).Code).To(Equal(403))
			}
			Expect(files).To(BeEmpty())
		})

		It("is logged as allowed when it fails", func() {
			options.Buckets = map[string]cloudflare.Bucket{"files": bucket{files: &files, err: errors.New("full")}}
			Expect(call("PUT", accounts+"/r2/buckets/files/objects/releases/a", strings.NewReader("a"), sign(nil, key)).Code).To(Equal(502))
			Expect(log[1].Allow).To(BeTrue())
			Expect(log[1].Reason).To(ContainSubstring("full"))
		})
	})

})
