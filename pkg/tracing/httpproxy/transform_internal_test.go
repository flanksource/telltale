// Specs for transforms, end to end: a client whose requests a mitm proxy
// decrypts, changes, sends on and records.

package httpproxy

import (
	"bufio"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	egresspolicy "github.com/flanksource/telltale/pkg/proxy/policy"
	tracehttp "github.com/flanksource/telltale/pkg/tracing/http"
)

var _ = Describe("a mitm proxy's transforms", func() {
	type got struct{ line, authorization, body string }
	var (
		upstream *httptest.Server
		ca       string
		mu       sync.Mutex
		reached  []got
		ended    chan struct{}
		recorded []tracehttp.Exchange
	)

	BeforeEach(func() {
		reached, recorded, ended = nil, nil, make(chan struct{})
		upstream = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			reached = append(reached, got{r.Method + " " + r.URL.String(), r.Header.Get("Authorization"), string(body)})
			mu.Unlock()
			if r.URL.Path == "/events" {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: one\n\n")
				w.(http.Flusher).Flush()
				<-ended
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":1,"email":"a@example.com"}`)
		}))
		DeferCleanup(upstream.Close)
		ca = filepath.Join(GinkgoT().TempDir(), "upstream.pem")
		Expect(os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}), 0o600)).To(Succeed())
	})

	// start serves a proxy with these options, and is a client that goes through it.
	start := func(options Options, dispatcher *egress.Dispatcher, token string) *http.Client {
		GinkgoHelper()
		options.Mode, options.UpstreamCA, options.Bodies = ModeMITM, ca, defaultBodies
		Expect(options.Validate()).To(Succeed())
		authority, err := newAuthority()
		Expect(err).NotTo(HaveOccurred())
		rec, err := listen(Params{Options: options}, newPolicy(1<<20, nil), authority, dispatcher, func(exchange tracehttp.Exchange) {
			mu.Lock()
			recorded = append(recorded, exchange)
			mu.Unlock()
		}, func(warning string) { Fail(warning) })
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(rec.close)
		pool := x509.NewCertPool()
		leaf, err := x509.ParseCertificate(authority.cert.Certificate[0])
		Expect(err).NotTo(HaveOccurred())
		pool.AddCert(leaf)
		pool.AddCert(upstream.Certificate())
		through := &url.URL{Scheme: "http", Host: rec.addr()}
		if token != "" {
			through.User = url.UserPassword("agent", token)
		}
		transport := &http.Transport{Proxy: http.ProxyURL(through), TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
		DeferCleanup(transport.CloseIdleConnections)
		return &http.Client{Transport: transport, Timeout: 10 * time.Second}
	}
	post := func(client *http.Client, path, authorization string) (int, string) {
		GinkgoHelper()
		r, err := http.NewRequest(http.MethodPost, upstream.URL+path, strings.NewReader(`{"n":1}`))
		Expect(err).NotTo(HaveOccurred())
		r.Header.Set("Content-Type", "application/json")
		if authorization != "" {
			r.Header.Set("Authorization", authorization)
		}
		response, err := client.Do(r)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = response.Body.Close() }()
		text, err := io.ReadAll(response.Body)
		Expect(err).NotTo(HaveOccurred())
		return response.StatusCode, string(text)
	}
	const change = `request.merge({"path": "/new", "body": request.body.merge({"n": 2})})`
	const redact = `response.merge({"body": response.body.omit(["email"])})`

	It("change what no endpoint routes, and the record has what the client saw", func() {
		client := start(Options{Transform: &egresspolicy.HTTPTransform{Request: change, Response: redact}}, nil, "")
		for range 2 { // over one tunnel
			status, text := post(client, "/old", "Bearer its-own")
			Expect(status).To(Equal(200))
			Expect(text).To(MatchJSON(`{"id":1}`))
		}
		Expect(reached).To(HaveLen(2))
		Expect(reached[1]).To(Equal(got{"POST /new", "Bearer its-own", `{"n":2}`}))
		Expect(recorded).To(HaveLen(2))
		Expect(recorded[0].URL).To(HaveSuffix("/old"))
		Expect(recorded[0].Request.PostData.Text).To(Equal(`{"n":1}`))
		Expect(recorded[0].Response.Content.Text).To(MatchJSON(`{"id":1}`))
		Expect(recorded[0].Comment).To(ContainSubstring("changed by the proxy"))
	})

	It("leave a host that is out of scope alone", func() {
		client := start(Options{Hosts: []string{"*.example.com"}, Transform: &egresspolicy.HTTPTransform{Request: change}}, nil, "")
		_, text := post(client, "/old", "")
		Expect(text).To(ContainSubstring("email"))
		Expect(reached[0].line).To(Equal("POST /old"))
	})

	It("let nothing pass when they fail, which the record explains", func() {
		client := start(Options{Transform: &egresspolicy.HTTPTransform{Request: `request.body.n == 1 ? test.Fail(["no"]) : request`}}, nil, "")
		status, text := post(client, "/old", "")
		Expect(status).To(Equal(403))
		Expect(text).To(Equal("telltale-proxy: the proxy does not let this request through\n"))
		Expect(reached).To(BeEmpty())
		Expect(recorded[0].Comment).To(ContainSubstring("the request transform of the proxy: the expression failed"))

		client = start(Options{Transform: &egresspolicy.HTTPTransform{Response: `response.merge({"body": response.body.missing})`}}, nil, "")
		status, text = post(client, "/old", "")
		Expect(status).To(Equal(502))
		Expect(text).To(And(ContainSubstring("could not be changed"), Not(ContainSubstring("example.com"))))
		Expect(recorded[1].Error).To(ContainSubstring("the response transform of the proxy"))
	})

	It("pass events on as they come", func() {
		client := start(Options{Transform: &egresspolicy.HTTPTransform{Response: "response"}}, nil, "")
		response, err := client.Get(upstream.URL + "/events")
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = response.Body.Close() }()
		defer close(ended)
		Expect(bufio.NewReader(response.Body).ReadString('\n')).To(Equal("data: one\n"))
	})

	Describe("in a policy", func() {
		var (
			token      string
			auth       Auth
			dispatcher func(egresspolicy.Spec) *egress.Dispatcher
		)
		BeforeEach(func() {
			key, err := rsa.GenerateKey(rand.Reader, 2048)
			Expect(err).NotTo(HaveOccurred())
			number := base64.RawURLEncoding.EncodeToString
			keys, err := json.Marshal(map[string]any{"keys": []any{map[string]string{
				"kty": "RSA", "kid": "k", "use": "sig", "n": number(key.N.Bytes()), "e": number(big.NewInt(int64(key.E)).Bytes()),
			}}})
			Expect(err).NotTo(HaveOccurred())
			auth = Auth{Mode: AuthOIDC, OIDC: []identity.Config{{Name: "k8s", Issuer: "https://issuer.example.com", Audience: "telltale", JWKS: string(keys)}}}
			unsigned := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
				"iss": "https://issuer.example.com", "aud": "telltale", "sub": "coder", "exp": time.Now().Add(time.Hour).Unix(),
			})
			unsigned.Header["kid"] = "k"
			token, err = unsigned.SignedString(key)
			Expect(err).NotTo(HaveOccurred())

			dispatcher = func(spec egresspolicy.Spec) *egress.Dispatcher {
				p := egresspolicy.EgressPolicy{Spec: spec}
				p.Name = "coders"
				p.Spec.Principals = []egresspolicy.Principal{{Provider: "k8s", Subject: "coder"}}
				connect := func(endpoint.Policy) (egress.Upstream, error) {
					return egress.Upstream{Type: "http", URL: upstream.URL + "/api", Transport: func() (http.RoundTripper, error) {
						return authenticated{upstream.Client().Transport}, nil
					}}, nil
				}
				d, err := egress.New(connect, []endpoint.Policy{{Name: "api", Connection: "connection://api", Placeholder: "stand-in"}}, []egresspolicy.EgressPolicy{p}, evaluate)
				Expect(err).NotTo(HaveOccurred())
				return d
			}
		})
		rules := func(actions ...string) []egresspolicy.Rule {
			return []egresspolicy.Rule{{Endpoints: []string{"api"}, Actions: actions}}
		}

		It("change what its endpoint routes, for its callers", func() {
			client := start(Options{Auth: auth}, dispatcher(egresspolicy.Spec{Rules: rules("new:write"), Transform: &egresspolicy.Transform{
				Request:  `request.merge({"path": "/api/new", "body": {"by": caller.subject}})`,
				Response: redact,
			}}), token)
			status, text := post(client, "/api/old", "Bearer stand-in")
			Expect(status).To(Equal(200), text)
			Expect(text).To(MatchJSON(`{"id":1}`))
			Expect(reached).To(Equal([]got{{"POST /api/new", "Bearer real", `{"by":"coder"}`}}))
			Expect(recorded[0].URL).To(HaveSuffix("/api/old"))
			Expect(recorded[0].Comment).To(ContainSubstring("permitted by coders#0; authenticated by connection://api; changed by policy coders"))
		})

		It("leave the rest to the proxy's own, which cannot lead back to the endpoint", func() {
			own := Options{Auth: auth, Transform: &egresspolicy.HTTPTransform{Request: `request.merge({"path": request.path == "/in" ? "/api/x" : "/changed"})`}}
			client := start(own, dispatcher(egresspolicy.Spec{Rules: rules("**:*")}), token)
			post(client, "/api/old", "Bearer stand-in")
			post(client, "/other", "")
			status, _ := post(client, "/in", "")
			Expect(status).To(Equal(403))
			Expect(reached).To(Equal([]got{{"POST /api/old", "Bearer real", `{"n":1}`}, {"POST /changed", "", `{"n":1}`}}))
			Expect(recorded[2].Comment).To(ContainSubstring("whose policies did not see it"))
		})
	})

	DescribeTable("are refused at the start", func(options Options, why string) {
		options.Bodies = defaultBodies
		Expect(options.Validate()).To(MatchError(ContainSubstring(why)))
	},
		Entry("where https cannot be read", Options{Mode: ModeConnect, Transform: &egresspolicy.HTTPTransform{Request: "request"}}, `transform applies only to mode "mitm"`),
		Entry("with nothing", Options{Mode: ModeMITM, Transform: &egresspolicy.HTTPTransform{}}, "neither request nor response"),
		Entry("with a mistake", Options{Mode: ModeMITM, Transform: &egresspolicy.HTTPTransform{Request: "response"}}, "transform.request: "),
	)
})

type authenticated struct{ http.RoundTripper }

func (a authenticated) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer real")
	return a.RoundTripper.RoundTrip(r)
}
