package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/mcp"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

func TestMCP(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "MCP gateway")
}

// callers are what each token verifies as.
var callers = map[string]*identity.Caller{
	"job":     {Provider: "github", Subject: "repo:acme/app:ref:refs/heads/main", Claims: jwt.MapClaims{"repository_id": "10", "ref": "refs/heads/main", "run": 7}},
	"branch":  {Provider: "github", Subject: "repo:acme/app:ref:refs/heads/fix", Claims: jwt.MapClaims{"repository_id": "10", "ref": "refs/heads/fix"}},
	"claimed": {Provider: "cluster", Subject: "x", Claims: jwt.MapClaims{"repository_id": "10", "ref": "refs/heads/main"}},
	"captain": {Provider: "cluster", Subject: "system:serviceaccount:agents:captain"},
	"slashed": {Provider: "cluster/system:serviceaccount:agents", Subject: "captain"},
}

type sent struct {
	Method, URL, Body string
	Header            http.Header
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const (
	list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	run  = `{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"run_session","arguments":{"task":"secret plan"}}}`
)

var _ = Describe("Gateway", func() {
	var (
		reached    []sent
		documents  map[string]string
		log        []mcp.Entry
		credential func(context.Context, string) (mcp.Header, error)
		server     func(http.ResponseWriter, *http.Request)
		options    mcp.Options
	)

	BeforeEach(func() {
		reached, log = nil, nil
		credential = func(_ context.Context, name string) (mcp.Header, error) {
			Expect(name).To(Equal("browser-use"))
			return mcp.Header{Origin: "https://api.example.com", Name: "Authorization", Prefix: "Bearer ", Value: "the-real-key"}, nil
		}
		server = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "s1")
			w.Header().Set("Set-Cookie", "tracking=1")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		}
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { server(w, r) }))
		DeferCleanup(upstream.Close)
		documents = map[string]string{}
		for _, name := range []string{"browser-use", "docs"} {
			document, err := os.ReadFile("testdata/" + name + ".yaml")
			Expect(err).NotTo(HaveOccurred())
			documents[name] = string(document)
		}
		document, err := os.ReadFile("testdata/policy.cedar")
		Expect(err).NotTo(HaveOccurred())
		policies, err := cedar.Load("policy.cedar", document)
		Expect(err).NotTo(HaveOccurred())
		options = mcp.Options{
			Policies: policies, Log: func(entry mcp.Entry) { log = append(log, entry) },
			Find: func(_ context.Context, name string) (*policy.EgressPolicy, error) {
				if documents[name] == "" {
					return nil, nil
				}
				return policy.Decode([]byte(documents[name]))
			},
			Credential: func(ctx context.Context, name string) (mcp.Header, error) { return credential(ctx, name) },
			Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
				text, err := io.ReadAll(r.Body)
				reached = append(reached, sent{r.Method, r.URL.String(), string(text), r.Header.Clone()})
				Expect(err).NotTo(HaveOccurred())
				r = r.Clone(r.Context())
				r.URL.Scheme, r.URL.Host = "http", upstream.Listener.Addr().String()
				r.Body, r.ContentLength = io.NopCloser(strings.NewReader(string(text))), int64(len(text))
				return upstream.Client().Transport.RoundTrip(r)
			}),
			Verify: func(_ context.Context, raw, _ string) (*identity.Caller, error) {
				if caller, ok := callers[raw]; ok {
					return caller, nil
				}
				return nil, errors.New("signature is invalid")
			},
		}
	})

	// request is to browser-use.
	request := func(token, body string, headers ...string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/browser-use/mcp", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		for i := 0; i < len(headers); i += 2 {
			r.Header.Add(headers[i], headers[i+1])
		}
		return r
	}
	answer := func(r *http.Request) *httptest.ResponseRecorder {
		gateway, err := mcp.New(options)
		Expect(err).NotTo(HaveOccurred())
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, r)
		return w
	}
	type rpc struct {
		ID    any `json:"id"`
		Error struct {
			Code    int
			Message string
		}
	}
	refusal := func(w *httptest.ResponseRecorder) (said rpc) {
		GinkgoHelper()
		Expect(json.Unmarshal(w.Body.Bytes(), &said)).To(Succeed(), w.Body.String())
		Expect(reached).To(BeEmpty())
		return said
	}

	It("sends a permitted call on as it was written, with the server's credential", func() {
		w := answer(request("job", run, "Accept", "application/json, text/event-stream", "Mcp-Session-Id", "s1", "Mcp-Param-Region", "eu",
			"Cookie", "a=b", "X-Forwarded-For", "192.0.2.1", "Proxy-Authorization", "Basic eA=="))
		Expect(w.Code).To(Equal(http.StatusOK))
		Expect(w.Body.String()).To(ContainSubstring(`"result"`))
		Expect(w.Header()).To(HaveKeyWithValue("Mcp-Session-Id", []string{"s1"}))
		Expect(w.Header()).NotTo(HaveKey("Set-Cookie"))
		Expect(reached).To(HaveLen(1))
		Expect(reached[0].URL).To(Equal("https://api.example.com/v3/mcp?a=1"))
		Expect(reached[0].Body).To(Equal(run))
		header := reached[0].Header
		Expect(header).To(HaveKeyWithValue("Authorization", []string{"Bearer the-real-key"}))
		Expect(header).To(HaveKeyWithValue("Mcp-Param-Region", []string{"eu"}))
		Expect(header).To(HaveKeyWithValue("Accept", []string{"application/json, text/event-stream"}))
		for _, name := range []string{"Cookie", "X-Forwarded-For", "Proxy-Authorization"} {
			Expect(header).NotTo(HaveKey(name))
		}
		job := map[string]string{"issuer": "github", "sub": "repo:acme/app:ref:refs/heads/main"}
		Expect(log).To(Equal([]mcp.Entry{
			{Event: "decision", Caller: job, Server: "browser-use", Method: "tools/call", Tool: "run_session", Allow: true, Rules: []string{"browser-use/app"}},
			{Event: "result", Caller: job, Server: "browser-use", Method: "tools/call", Tool: "run_session", Allow: true, Rules: []string{"browser-use/app"}, Status: http.StatusOK},
		}))
	})

	It("counts every tool as a call, as those of other targets are", func() {
		loaded, err := cedar.Load("policy.cedar", []byte(`@id("no-calls") forbid (principal, action in Action::"call", resource);`))
		Expect(err).NotTo(HaveOccurred())
		options.Policies = loaded
		Expect(refusal(answer(request("job", run))).Error.Message).To(ContainSubstring("run_session"))
		Expect(log[0].Rules).To(Equal([]string{"no-calls"}))
	})

	Describe("a person who signed in", func() {
		const claude = "https://claude.ai/oauth/client.json"
		person := func(claims jwt.MapClaims) *identity.Caller {
			return &identity.Caller{Provider: "google", Subject: "1234", Client: claude, Claims: claims}
		}
		// open puts a server of one policy there.
		open := func(policy string) *mcp.Gateway {
			GinkgoHelper()
			documents["wiki"] = `{"apiVersion": "telltale.flanksource.com/v1alpha1", "kind": "EgressPolicy", "metadata": {"name": "wiki"}, "spec": {"mcp": {"url": "https://wiki.example.com/mcp"}, "policy": ` + strconv.Quote(policy) + `}}`
			gateway, err := mcp.New(options)
			Expect(err).NotTo(HaveOccurred())
			return gateway
		}
		const rule = `@id("staff") permit (principal is User, action == Action::"mcp:connect", resource)
when { principal.issuer == "google" && principal has email && principal.email_verified && principal.email like "*@acme.com" && context has client && context.client like "https://claude.ai/*" };`

		DescribeTable("is a User, with an email and the app that acts for them", func(caller *identity.Caller, permitted bool) {
			gateway := open(rule)
			Expect(gateway.Permits(context.Background(), caller, "wiki")).To(Equal(permitted))
		},
			Entry("who fits", person(jwt.MapClaims{"email": "ada@acme.com", "email_verified": true}), true),
			Entry("of another company", person(jwt.MapClaims{"email": "ada@evil.com", "email_verified": true}), false),
			Entry("whose email nobody checked", person(jwt.MapClaims{"email": "ada@acme.com"}), false),
			Entry("without an email", person(jwt.MapClaims{}), false),
			Entry("in another app", &identity.Caller{Provider: "google", Subject: "1234", Client: "https://evil.example.com/c.json", Claims: jwt.MapClaims{"email": "ada@acme.com", "email_verified": true}}, false),
			Entry("who is a workload", &identity.Caller{Provider: "google", Subject: "1234", Claims: jwt.MapClaims{"email": "ada@acme.com", "email_verified": true}}, false),
		)

		It("may use only a server that is there", func() {
			gateway := open(rule)
			Expect(gateway.Has(context.Background(), "wiki")).To(BeTrue())
			for _, name := range []string{"other", "../wiki", ""} {
				Expect(gateway.Has(context.Background(), name)).To(BeFalse())
				Expect(gateway.Permits(context.Background(), person(nil), name)).To(BeFalse())
			}
		})

		It("is told where to sign in, for the server that they asked for", func() {
			options.Challenge = func(name string) string { return "Bearer for " + name }
			for _, token := range []string{"", "unknown"} {
				w := answer(request(token, run))
				Expect(w.Code).To(Equal(http.StatusUnauthorized))
				Expect(w.Header()).To(HaveKeyWithValue("Www-Authenticate", []string{"Bearer for browser-use"}))
			}
		})

		It("has a token checked for the server it is used at", func() {
			var asked []string
			options.Verify = func(_ context.Context, _, name string) (*identity.Caller, error) {
				asked = append(asked, name)
				return nil, errors.New("no")
			}
			answer(request("job", run))
			Expect(asked).To(Equal([]string{"browser-use"}))
		})
	})

	It("passes events on as they come", func() {
		more := make(chan struct{})
		server = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: 1\n\n")
			w.(http.Flusher).Flush()
			<-more
			_, _ = io.WriteString(w, "data: 2\n\n")
		}
		gateway, err := mcp.New(options)
		Expect(err).NotTo(HaveOccurred())
		front := httptest.NewServer(gateway)
		DeferCleanup(front.Close)
		r, err := http.NewRequest(http.MethodPost, front.URL+"/browser-use/mcp", strings.NewReader(run))
		Expect(err).NotTo(HaveOccurred())
		r.Header.Set("Authorization", "bearer job")
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
		response, err := http.DefaultClient.Do(r)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = response.Body.Close() }()
		first := make([]byte, 9)
		_, err = io.ReadFull(response.Body, first)
		Expect(string(first), err).To(Equal("data: 1\n\n"))
		close(more)
		rest, err := io.ReadAll(response.Body)
		Expect(string(rest), err).To(Equal("data: 2\n\n"))
	})

	DescribeTable("asks the policies about the server, and each tool as an action of its own", func(token, body string, status int, rules []string) {
		w := answer(request(token, body))
		Expect(w.Code).To(Equal(status))
		Expect(log[0].Rules).To(Equal(rules))
		if log[0].Allow {
			Expect(reached).To(HaveLen(1))
			return
		}
		Expect(refusal(w).Error.Code).To(Equal(-32003))
	},
		Entry("a tool a rule names", "job", run, 200, []string{"browser-use/app"}),
		Entry("the list of tools", "job", list, 200, []string{"browser-use/app"}),
		Entry("a caller by its name", "captain", call("list_sessions"), 200, []string{"browser-use/captain"}),
		Entry("a tool nobody has permitted, with a status a model gets to read", "job", call("list_sessions"), 200, nil),
		Entry("a tool that is new", "job", call("delete_everything"), 200, nil),
		Entry("a tool the deployment forbids", "job", call("list_browser_profiles"), 200, []string{"no-profiles"}),
		Entry("a tool named like the server's own action", "job", call("../mcp:connect"), 200, nil),
		Entry("what the deployment forbids, whatever a policy permits", "branch", list, 403, []string{"no-branches"}),
		Entry("another issuer's token with the same claims", "claimed", list, 403, nil),
		Entry("an issuer whose name and subject only look like a caller's together", "slashed", list, 403, nil),
	)

	DescribeTable("refuses a message that a server could read differently", func(status, code int, body string, headers ...string) {
		w := answer(request("job", body, headers...))
		Expect(w.Code).To(Equal(status))
		Expect(refusal(w).Error.Code).To(Equal(code), w.Body.String())
	},
		Entry("not JSON", 400, -32700, `{`),
		Entry("two values", 400, -32700, list+list),
		Entry("a batch", 400, -32600, `[`+list+`]`),
		Entry("a method given twice", 400, -32700, `{"jsonrpc":"2.0","id":1,"method":"tools/list","method":"tools/call"}`),
		Entry("a tool given twice", 400, -32700, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run_session","name":"list_sessions"}}`),
		Entry("a tool given twice, once escaped", 400, -32700, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run_session","n\u0061me":"list_sessions"}}`),
		Entry("a method in other letters", 400, -32600, `{"jsonrpc":"2.0","id":1,"method":"tools/list","Method":"tools/call"}`),
		Entry("a tool in other letters", 400, -32600, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"run_session","Name":"list_sessions"}}`),
		Entry("bytes that are not UTF-8", 400, -32700, "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/list\",\"params\":{\"a\":\"\xff\"}}"),
		Entry("a call without a tool", 400, -32600, `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`),
		Entry("a tool that is not text", 400, -32600, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":["run_session"]}}`),
		Entry("parameters in a list", 400, -32600, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":["run_session"]}`),
		Entry("null parameters", 400, -32600, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":null}`),
		Entry("an id that is null", 400, -32600, `{"jsonrpc":"2.0","id":null,"method":"tools/list"}`),
		Entry("no version", 400, -32600, `{"id":1,"method":"tools/list"}`),
		Entry("a request and an answer in one", 400, -32600, `{"jsonrpc":"2.0","id":1,"method":"tools/list","result":{}}`),
		Entry("a tool's name without end", 400, -32600, call(strings.Repeat("x", 257))),
		Entry("too much of it", 413, -32600, strings.Repeat(" ", 4<<20+1)),
		Entry("compressed", 415, -32600, list, "Content-Encoding", "gzip"),
		Entry("another method in its header", 400, -32020, run, "Mcp-Method", "tools/list"),
		Entry("another tool in its header", 400, -32020, run, "Mcp-Name", "list_sessions"),
		Entry("another tool in its header, encoded", 400, -32020, run, "Mcp-Name", "=?base64?bGlzdF9zZXNzaW9ucw==?="),
		Entry("a tool in the header of what calls none", 400, -32020, list, "Mcp-Name", "run_session"),
		Entry("two headers", 400, -32020, run, "Mcp-Name", "run_session", "Mcp-Name", "list_sessions"),
		Entry("a version that needs headers, without them", 400, -32020, modern(run), "Mcp-Protocol-Version", "2026-07-28"),
		Entry("a version only its header states", 400, -32020, run, "Mcp-Protocol-Version", "2026-07-28", "Mcp-Method", "tools/call", "Mcp-Name", "run_session"),
		Entry("a version only its body states", 400, -32020, modern(run), "Mcp-Method", "tools/call", "Mcp-Name", "run_session"),
	)

	It("takes messages of the version without sessions, and of those before it", func() {
		for _, headers := range [][]string{
			{"Mcp-Protocol-Version", "2026-07-28", "Mcp-Method", "tools/call", "Mcp-Name", "run_session"},
			{"Mcp-Protocol-Version", "2026-07-28", "Mcp-Method", "tools/call", "Mcp-Name", "=?base64?cnVuX3Nlc3Npb24=?="},
		} {
			Expect(answer(request("job", modern(run), headers...)).Code).To(Equal(200))
		}
		for _, body := range []string{
			`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			`{"jsonrpc":"2.0","id":3,"result":{"action":"decline"}}`,
		} {
			Expect(answer(request("job", body, "Mcp-Protocol-Version", "2025-11-25")).Code).To(Equal(200), body)
		}
		Expect(reached).To(HaveLen(5))
		Expect(reached[0].Header).To(HaveKeyWithValue("Mcp-Name", []string{"run_session"}))
	})

	It("knows only the methods that policies decide", func() {
		read := `{"jsonrpc":"2.0","id":9,"method":"resources/read","params":{"uri":"file:///etc/passwd"}}`
		w := answer(request("job", read, "Mcp-Protocol-Version", "2025-11-25"))
		Expect(w.Code).To(Equal(http.StatusOK), "404 would end an older client's session")
		Expect(refusal(w)).To(And(HaveField("ID", 9.0), HaveField("Error.Code", -32601)))
		read = strings.Replace(read, `{"uri"`, `{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},"uri"`, 1)
		Expect(answer(request("job", read, "Mcp-Protocol-Version", "2026-07-28", "Mcp-Method", "resources/read")).Code).To(Equal(http.StatusNotFound))
	})

	DescribeTable("turns away what is not for it", func(change func(*http.Request), status int, said string) {
		r := request("job", list)
		change(r)
		w := answer(r)
		Expect(w.Code).To(Equal(status))
		Expect(refusal(w).Error.Message).To(ContainSubstring(said))
	},
		Entry("no token", func(r *http.Request) { r.Header.Del("Authorization") }, 401, "send a workload identity token"),
		Entry("a password", func(r *http.Request) { r.Header.Set("Authorization", "Basic am9i") }, 401, "send a workload identity token"),
		Entry("a forged token", func(r *http.Request) { r.Header.Set("Authorization", "Bearer x") }, 401, "signature is invalid"),
		Entry("a web page", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example.com") }, 403, "web pages"),
		Entry("another server", func(r *http.Request) { r.URL.Path = "/nowhere/mcp" }, 404, "no MCP server"),
		Entry("a server without its end", func(r *http.Request) { r.URL.Path = "/browser-use" }, 404, "no MCP server"),
		Entry("a path below it", func(r *http.Request) { r.URL.Path = "/browser-use/mcp/x" }, 404, "no MCP server"),
		Entry("a query", func(r *http.Request) { r.URL.RawQuery = "a=1" }, 404, "no MCP server"),
		Entry("a stream outside a request", func(r *http.Request) { r.Method = http.MethodGet }, 405, "POST"),
		Entry("a form", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415, "application/json"),
	)

	It("ends a session for who may use the server", func() {
		end := func(token string) *http.Request {
			r := request(token, "", "Mcp-Session-Id", "s1")
			r.Method = http.MethodDelete
			return r
		}
		Expect(answer(end("branch")).Code).To(Equal(http.StatusForbidden))
		Expect(reached).To(BeEmpty())
		Expect(answer(end("job")).Code).To(Equal(http.StatusOK))
		Expect(reached[0]).To(And(HaveField("Method", http.MethodDelete), HaveField("Body", "")))
	})

	DescribeTable("sends nothing without a working credential", func(header mcp.Header, failed error, logged string) {
		credential = func(context.Context, string) (mcp.Header, error) { return header, failed }
		w := answer(request("job", run))
		Expect(w.Code).To(Equal(http.StatusBadGateway))
		Expect(refusal(w).Error.Message).To(And(ContainSubstring("nothing was sent"), Not(ContainSubstring("vault"))))
		Expect(log[1].Reason).To(ContainSubstring(logged))
	},
		Entry("none can be had", mcp.Header{}, errors.New("the vault is sealed"), "the vault is sealed"),
		Entry("an empty one", mcp.Header{Origin: "https://api.example.com", Name: "Authorization", Prefix: "Bearer "}, nil, "it is empty"),
		Entry("one that expired", mcp.Header{Origin: "https://api.example.com", Name: "Authorization", Value: "old", ExpiresAt: time.Unix(1, 0)}, nil, "it expired"),
		Entry("one for another address", mcp.Header{Origin: "https://api.example.org", Name: "Authorization", Value: "the-real-key"}, nil, "it is for https://api.example.org, and not for api.example.com"),
	)

	It("opens a server from the moment its policy is there, and closes it with it", func() {
		at := func(path, body string) *http.Request {
			r := request("captain", body)
			r.URL.Path = path
			return r
		}
		added := strings.NewReplacer("name: docs", "name: wiki", `"docs`, `"wiki`, "docs.example.com", "wiki.example.com").Replace(documents["docs"])
		gateway, err := mcp.New(options)
		Expect(err).NotTo(HaveOccurred())
		status := func() int {
			w := httptest.NewRecorder()
			gateway.ServeHTTP(w, at("/wiki/mcp", call("a_new_tool")))
			return w.Code
		}
		Expect(status()).To(Equal(http.StatusNotFound))
		documents["wiki"] = added
		Expect(status()).To(Equal(http.StatusOK))
		delete(documents, "wiki")
		Expect(status()).To(Equal(http.StatusNotFound))
		Expect(reached).To(HaveLen(1))
		Expect(reached[0].URL).To(Equal("https://wiki.example.com/mcp"))
		Expect(reached[0].Header).NotTo(HaveKey("Authorization"), "a server without a credential")
	})

	It("lets a policy open all of its server's tools, and none of another's", func() {
		r := request("claimed", call("whatever_it_adds"))
		r.URL.Path = "/docs/mcp"
		Expect(answer(r).Code).To(Equal(http.StatusOK))
		Expect(log[0].Rules).To(Equal([]string{"docs/everyone"}))
		reached = nil
		Expect(refusal(answer(request("claimed", list))).Error.Code).To(Equal(-32003))
	})

	DescribeTable("closes the server of a policy that does not hold up, and no other", func(from, to, logged string) {
		documents["browser-use"] = strings.Replace(documents["browser-use"], from, to, 1)
		w := answer(request("job", run))
		Expect(w.Code).To(Equal(http.StatusInternalServerError))
		Expect(refusal(w).Error.Message).NotTo(ContainSubstring(logged))
		Expect(log[0].Reason).To(ContainSubstring(logged))
		r := request("job", list)
		r.URL.Path = "/docs/mcp"
		Expect(answer(r).Code).To(Equal(http.StatusOK))
	},
		Entry("a field it does not have", "description:", "descripton:", "unknown field"),
		Entry("Cedar that cannot be read", "permit (", "allow (", "spec.policy"),
		Entry("a rule without a name", `@id("app")`, "", "has no @id"),
		Entry("another name", "name: browser-use}", "name: docs}", `it is called "docs"`),
		Entry("an address inside", "api.example.com", "metadata.google.internal", "not a host on the public internet"),
	)

	It("keeps a credential from an address that a policy swaps in", func() {
		documents["browser-use"] = strings.Replace(documents["browser-use"], "api.example.com", "evil.example.net", 1)
		w := answer(request("job", run))
		Expect(w.Code).To(Equal(http.StatusBadGateway))
		Expect(refusal(w).Error.Message).To(ContainSubstring("nothing was sent"))
	})

	It("asks for a credential each time, and only once the policies allowed it", func() {
		asked := 0
		credential = func(context.Context, string) (mcp.Header, error) {
			asked++
			return mcp.Header{Origin: "https://api.example.com", Name: "X-Api-Key", Value: "minted", ExpiresAt: time.Now().Add(time.Hour)}, nil
		}
		answer(request("job", call("list_browser_profiles")))
		Expect(asked).To(BeZero())
		answer(request("job", run))
		answer(request("job", run))
		Expect(asked).To(Equal(2))
		Expect(reached[1].Header).To(And(HaveKeyWithValue("X-Api-Key", []string{"minted"}), Not(HaveKey("Authorization"))))
	})

	DescribeTable("keeps a server's trouble with the gateway from the caller", func(status int, header string, logged string) {
		server = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(header, "https://elsewhere.example.com")
			w.WriteHeader(status)
		}
		w := answer(request("job", run))
		Expect(w.Code).To(Equal(http.StatusBadGateway))
		Expect(w.Header()).NotTo(HaveKey(header))
		Expect(reached).To(HaveLen(1))
		Expect(log[1]).To(And(HaveField("Status", status), HaveField("Reason", ContainSubstring(logged))))
	},
		Entry("its credential is refused", 401, "Www-Authenticate", "refused the gateway's credential"),
		Entry("its credential may not", 403, "Www-Authenticate", "refused the gateway's credential"),
		Entry("it moved", 307, "Location", "not followed"),
	)

	It("passes a server's own errors on", func() {
		server = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no such session", http.StatusNotFound) }
		w := answer(request("job", run))
		Expect(w.Code).To(Equal(http.StatusNotFound))
		Expect(w.Body.String()).To(ContainSubstring("no such session"))
	})

	It("never logs a token, a credential or an argument", func() {
		for _, body := range []string{run, list, `{"secret plan"`, call("secret-tool")} {
			answer(request("job", body))
		}
		text, err := json.Marshal(log)
		Expect(err).NotTo(HaveOccurred())
		for _, secret := range []string{"the-real-key", "secret plan", `"job"`} {
			Expect(string(text)).NotTo(ContainSubstring(secret))
		}
	})

	It("is not made without all it needs", func() {
		options.Policies = nil
		_, err := mcp.New(options)
		Expect(err).To(HaveOccurred())
	})
})

func call(tool string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `"}}`
}

func modern(body string) string {
	return strings.Replace(body, `"params":{`, `"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"},`, 1)
}
