package intercept_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json/jsontext"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/flanksource/commons/logger"
	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/intercept"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func TestIntercept(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "HTTP transforms")
}

func evaluate(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
	return transform.Evaluate(expression, variables)
}

// closing tells whether a body was closed.
type closing struct {
	io.Reader
	closed bool
}

func (c *closing) Close() error { c.closed = true; return nil }

var about = intercept.About{
	Caller:   &identity.Caller{Provider: "github", Subject: "repo:acme/app", Claims: jwt.MapClaims{"ref": "refs/heads/main"}},
	Endpoint: "api",
}

func textOf(body io.Reader) string {
	GinkgoHelper()
	if body == nil {
		return ""
	}
	raw, err := io.ReadAll(body)
	Expect(err).NotTo(HaveOccurred())
	return string(raw)
}

var _ = Describe("a request", func() {
	request := func(body string, headers ...string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "https://api.example.com/v1/a%2Fb?tag=x&tag=y&q=1", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer placeholder")
		r.Header["X-Team"] = []string{"a", "b"}
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		return r
	}
	change := func(expression string, r *http.Request) (*http.Request, error) {
		return intercept.Interceptor{Name: "policy p", Request: expression, Evaluate: evaluate, Credentials: []string{"X-Own"}}.ChangeRequest(r, about)
	}

	It("passes as it is when nothing changes it, whatever its JSON looks like", func() {
		body := `{ "id": 9007199254740993, "cost": 1.0, "a": "<b>" }`
		r := request(body)
		out, err := change("request", r)
		Expect(err).NotTo(HaveOccurred())
		Expect(textOf(out.Body)).To(Equal(body))
		Expect(out.Header).To(Equal(r.Header))
		Expect(out.URL.String()).To(Equal("https://api.example.com/v1/a%2Fb?tag=x&tag=y&q=1"))
		Expect(out.ContentLength).To(BeEquivalentTo(len(body)))
	})

	It("is given whole, but for its credentials and how it is packed", func() {
		r := request(`{"a":1}`, "X-Own", "hidden", "X-Api-Key", "hidden", "Cookie", "hidden", "Content-Encoding", "identity")
		var given map[string]jsontext.Value
		_, err := intercept.Interceptor{Request: "x", Evaluate: func(_ context.Context, _ string, variables map[string]jsontext.Value) (jsontext.Value, error) {
			given = variables
			return variables["request"], nil
		}}.ChangeRequest(r, about)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(given["request"])).To(MatchJSON(`{
			"method": "POST", "scheme": "https", "host": "api.example.com", "path": "/v1/a%2Fb",
			"query": {"tag": ["x", "y"], "q": "1"}, "body": {"a": 1},
			"headers": {"content-type": "application/json", "x-team": ["a", "b"], "x-own": "hidden"}
		}`))
		Expect(string(given["caller"])).To(MatchJSON(`{"issuer":"github","subject":"repo:acme/app","claims":{"ref":"refs/heads/main"}}`))
		Expect(string(given["endpoint"])).To(Equal(`"api"`))
	})

	It("gets what an expression makes of each part, and keeps the rest", func() {
		r := request(`{"model":"big","n":1}`)
		out, err := change(`request.merge({
			"method": "PUT", "path": "/v2/a%2Fb",
			"query": request.query.omit(["q"]).merge({"page": 2, "tag": ["z", "x"]}),
			"headers": request.headers.omit(["x-team"]).merge({"x-caller": caller.subject}),
			"body": request.body.merge({"model": "small"})
		})`, r)
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Method + " " + out.URL.String()).To(Equal("PUT https://api.example.com/v2/a%2Fb?page=2&tag=z&tag=x"))
		Expect(out.Header).To(Equal(http.Header{"Content-Type": {"application/json"}, "Authorization": {"Bearer placeholder"}, "X-Caller": {"repo:acme/app"}}))
		text := textOf(out.Body)
		Expect(text).To(MatchJSON(`{"model":"small","n":1}`))
		Expect(out.ContentLength).To(BeEquivalentTo(len(text)))
		again, err := out.GetBody()
		Expect(err).NotTo(HaveOccurred())
		Expect(textOf(again)).To(Equal(text))
		Expect(r.Method + r.URL.Path).To(Equal("POST/v1/a/b"))
		Expect(r.Header["X-Team"]).To(HaveLen(2))
	})

	It("can lose or get a body", func() {
		out, err := change(`request.omit(["body"])`, request(`{"a":1}`, "Content-Length", "7"))
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Body).To(BeIdenticalTo(http.NoBody))
		Expect(out.ContentLength).To(BeZero())
		Expect(out.Header).NotTo(HaveKey("Content-Length"))

		bare := httptest.NewRequest(http.MethodPost, "https://api.example.com/", nil)
		out, err = change(`request.merge({"body": {"a": [1]}})`, bare)
		Expect(err).NotTo(HaveOccurred())
		Expect(textOf(out.Body)).To(MatchJSON(`{"a":[1]}`))
		Expect(out.Header.Get("Content-Type")).To(Equal("application/json"))

		out, err = change(`request.merge({"body": request.body.replace("a", "b")})`, request("a=1", "Content-Type", "application/x-www-form-urlencoded"))
		Expect(err).NotTo(HaveOccurred())
		Expect(textOf(out.Body)).To(Equal("b=1"))
	})

	DescribeTable("keeps a body that no expression is given", func(why string, body io.Reader, headers ...string) {
		r := request("", headers...)
		r.Body, r.ContentLength = io.NopCloser(body), -1
		out, err := change(`request.unread == "`+why+`" && !has(request.body) ? request.merge({"headers": {"content-type": request.headers["content-type"]}}) : test.Fail(["no"])`, r)
		Expect(err).NotTo(HaveOccurred())
		Expect(textOf(out.Body)).To(HaveLen(map[string]int{"binary": 3, "encoded": 7, "large": 9 << 20}[why]))

		r = request("", headers...)
		r.Body, r.ContentLength = io.NopCloser(strings.NewReader("\xff\xfe!")), -1
		if why != "large" {
			_, err = change(`request.merge({"body": request.body.merge({"a": 1})})`, r)
			Expect(err).To(MatchError(ContainSubstring("failed on what it was given")))
		}
	},
		Entry("of another type", "binary", strings.NewReader("\x00\x01\x02"), "Content-Type", "application/octet-stream"),
		Entry("that is not text", "binary", strings.NewReader("\xff\xfe!"), "Content-Type", "text/plain"),
		Entry("that is compressed", "encoded", strings.NewReader("{a:1}:)"), "Content-Encoding", "gzip"),
		Entry("that is large", "large", strings.NewReader(strings.Repeat(" ", 9<<20))),
	)

	It("does not touch a body of another type before it is sent", func() {
		r := request("", "Content-Type", "application/octet-stream")
		body := &closing{Reader: strings.NewReader("file")}
		r.Body, r.ContentLength = body, 4
		out, err := change("request", r)
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Body).To(BeIdenticalTo(body))
	})

	It("closes the body that another takes the place of", func() {
		r := request("")
		body := &closing{Reader: strings.NewReader(`{"a":1}`)}
		r.Body, r.ContentLength = body, 7
		out, err := change(`request.merge({"body": {}})`, r)
		Expect(err).NotTo(HaveOccurred())
		Expect(out.Body.Close()).To(Succeed())
		Expect(body.closed).To(BeTrue())
	})

	It("is given JSON that could be read in two ways as text", func() {
		out, err := change(`type(request.body) == string ? request : test.Fail(["no"])`, request(`{"model":"a","model":"b"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(textOf(out.Body)).To(Equal(`{"model":"a","model":"b"}`))
	})

	DescribeTable("is refused when an expression", func(expression, why string) {
		_, err := change(expression, request(`{"secret":"shh"}`))
		Expect(err).To(MatchError(And(HavePrefix("the request transform of policy p: "), ContainSubstring(why), Not(ContainSubstring("shh")))))
		Expect(intercept.ReplyTo(err)).To(Equal("policy p does not let this request through"))
	},
		Entry("fails", `request.merge({"path": request.body.missing})`, "failed on what it was given"),
		Entry("says so", `test.Fail([request.body.secret])`, "failed on what it was given"),
		Entry("does not give a request", `"no"`, "not an object"),
		Entry("leaves out a part", `{"method": "GET"}`, "has no path"),
		Entry("leaves out the headers", `request.omit(["headers"])`, "has no headers"),
		Entry("misspells a part", `request.merge({"header": {}})`, "more than method"),
		Entry("sends it elsewhere", `request.merge({"host": "evil.example.com"})`, "host cannot be changed"),
		Entry("takes TLS off", `request.merge({"scheme": "http"})`, "scheme cannot be changed"),
		Entry("sets a credential", `request.merge({"headers": {"authorization": "Bearer x"}})`, "sets authorization"),
		Entry("sets the endpoint's own", `request.merge({"headers": {"x-own": "x"}})`, "sets x-own"),
		Entry("sets the length", `request.merge({"headers": {"content-length": "1"}})`, "sets content-length"),
		Entry("smuggles a header", `request.merge({"headers": {"x-a": "1\r\nx-b: 2"}})`, "value of x-a"),
		Entry("sets a header twice", `request.merge({"headers": {"x-a": "1", "X-A": "2"}})`, "there twice"),
		Entry("gives a header an object", `request.merge({"headers": {"x-a": {}}})`, "object of texts"),
		Entry("smuggles a query", `request.merge({"path": "/a?b=1"})`, "path"),
		Entry("smuggles a host", `request.merge({"path": "//evil.example.com/a"})`, "path"),
		Entry("makes a tunnel", `request.merge({"method": "CONNECT"})`, "method"),
		Entry("makes a body of another type", `request.merge({"headers": {"content-type": "text/plain"}, "body": {}})`, "not text"),
	)
})

var _ = Describe("a response", func() {
	var (
		server *httptest.Server
		serve  http.HandlerFunc
	)
	BeforeEach(func() {
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serve(w, r) }))
		DeferCleanup(server.Close)
	})
	send := func(r *http.Request, expressions ...string) (*http.Response, error) {
		var by []intercept.Interceptor
		for _, expression := range expressions {
			by = append(by, intercept.Interceptor{Name: "policy p", Response: expression, Evaluate: evaluate})
		}
		response, err := intercept.Around(server.Client().Transport, about, by...).RoundTrip(r)
		if err == nil {
			DeferCleanup(response.Body.Close)
		}
		return response, err
	}
	get := func(target string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, server.URL+target, nil)
		Expect(err).NotTo(HaveOccurred())
		return r
	}
	answer := func(kind, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Digest", "sha-256=abc")
			w.Header().Add("Set-Cookie", "a=1")
			_, _ = io.WriteString(w, body)
		}
	}

	It("gets what an expression makes of it", func() {
		serve = answer("application/json", `{"items":[{"id":1,"email":"a@b.c"},{"id":2}]}`)
		response, err := send(get("/users"), `response.merge({
			"status": 203,
			"headers": response.headers.merge({"x-path": request.path + " " + caller.subject}),
			"body": {"items": response.body.items.map(i, i.omit(["email"]))}
		})`)
		Expect(err).NotTo(HaveOccurred())
		Expect(response.Status).To(Equal("203 Non-Authoritative Information"))
		text := textOf(response.Body)
		Expect(text).To(MatchJSON(`{"items":[{"id":1},{"id":2}]}`))
		Expect(response.ContentLength).To(BeEquivalentTo(len(text)))
		Expect(response.Header.Get("X-Path")).To(Equal("/users repo:acme/app"))
		Expect(response.Header).NotTo(HaveKey("Digest"))
		Expect(response.Header["Set-Cookie"]).To(Equal([]string{"a=1"}))
	})

	It("is changed by the last first", func() {
		serve = answer("text/plain", "x")
		response, err := send(get("/"), `response.merge({"body": response.body + "1"})`, "", `response.merge({"body": response.body + "2"})`)
		Expect(err).NotTo(HaveOccurred())
		Expect(textOf(response.Body)).To(Equal("x21"))
	})

	It("is read although the client would take it compressed", func() {
		serve = func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Header.Get("Accept-Encoding")).To(Equal("gzip"))
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			var packed bytes.Buffer
			writer := gzip.NewWriter(&packed)
			_, _ = io.WriteString(writer, `{"a":1}`)
			_ = writer.Close()
			_, _ = w.Write(packed.Bytes())
		}
		r := get("/")
		r.Header.Set("Accept-Encoding", "br, gzip")
		response, err := send(r, `response.merge({"body": response.body.merge({"b": 2})})`)
		Expect(err).NotTo(HaveOccurred())
		Expect(textOf(response.Body)).To(MatchJSON(`{"a":1,"b":2}`))
		Expect(response.Header).NotTo(HaveKey("Content-Encoding"))
	})

	DescribeTable("that may never end passes as it comes", func(kind, target string) {
		more := make(chan struct{})
		serve = func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			_, _ = io.WriteString(w, "one\n")
			w.(http.Flusher).Flush()
			<-more
		}
		defer close(more)
		response, err := send(get(target), `response.unread == "stream" ? response.merge({"headers": response.headers.merge({"x-seen": "yes"})}) : response`)
		Expect(err).NotTo(HaveOccurred())
		Expect(response.Header.Get("X-Seen")).To(Equal("yes"))
		first := make([]byte, 4)
		Expect(io.ReadFull(response.Body, first)).To(Equal(4))
	},
		Entry("events", "text/event-stream", "/"),
		Entry("a watch", "application/json", "/api/v1/pods?watch=true"),
		Entry("a log", "text/plain", "/api/v1/namespaces/a/pods/b/log?follow=true"),
	)

	It("cannot be read as events, which lets nothing pass", func() {
		serve = answer("text/event-stream", "data: secret\n\n")
		_, err := send(get("/"), `response.merge({"body": response.body.replace("secret", "")})`)
		Expect(err).To(MatchError(ContainSubstring("failed on what it was given")))
		Expect(intercept.ReplyTo(err)).To(Equal("the server answered, but its answer could not be changed as policy p says"))
	})

	It("without a body stays without one", func() {
		serve = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "7")
		}
		head := get("/")
		head.Method = http.MethodHead
		response, err := send(head, "response")
		Expect(err).NotTo(HaveOccurred())
		Expect(response.Header.Get("Content-Length")).To(Equal("7"))
		_, err = send(head, `response.merge({"body": {}})`)
		Expect(err).To(MatchError(ContainSubstring("has no body")))

		serve = answer("application/json", `{"a":1}`)
		_, err = send(get("/"), `response.merge({"status": 204})`)
		Expect(err).To(MatchError(ContainSubstring("has no body")))
		response, err = send(get("/"), `{"status": 204, "headers": {}}`)
		Expect(err).NotTo(HaveOccurred())
		Expect(response.StatusCode).To(Equal(204))
		Expect(textOf(response.Body)).To(BeEmpty())
	})

	DescribeTable("lets nothing pass when an expression", func(expression, why string) {
		serve = answer("application/json", `{"a":1}`)
		_, err := send(get("/"), expression)
		Expect(err).To(MatchError(And(HavePrefix("the response transform of policy p: "), ContainSubstring(why))))
	},
		Entry("sets a cookie", `response.merge({"headers": {"set-cookie": "a=2"}})`, "sets set-cookie"),
		Entry("changes the protocol", `response.merge({"status": 101})`, "status"),
		Entry("leaves out the status", `response.omit(["status"])`, "status"),
		Entry("adds a part", `response.merge({"path": "/"})`, "more than status"),
	)
})

var _ = It("answers for a reverse proxy, whose credential no expression sees", func() {
	var authorization string
	next := roundTripper(func(r *http.Request) (*http.Response, error) {
		r.Header.Set("Authorization", "Bearer real")
		authorization = r.Header.Get("Authorization")
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/plain"}}, Body: io.NopCloser(strings.NewReader("hi")), ContentLength: 2}, nil
	})
	send := func(request, response string) *http.Response {
		GinkgoHelper()
		r := httptest.NewRequest(http.MethodGet, "https://cluster.example.com/api", nil)
		answer, err := intercept.Interceptor{Name: "the proxy", Request: request, Response: response, Evaluate: evaluate}.RoundTripper(next).RoundTrip(r)
		Expect(err).NotTo(HaveOccurred())
		return answer
	}
	Expect(textOf(send(`request`, `has(request.headers.authorization) ? test.Fail(["seen"]) : response.merge({"body": "bye"})`).Body)).To(Equal("bye"))
	Expect(authorization).To(Equal("Bearer real"))
	Expect(send(`test.Fail(["no"])`, "").StatusCode).To(Equal(403))
	Expect(send("", `test.Fail(["no"])`).StatusCode).To(Equal(502))
	Expect(textOf(send("", "").Body)).To(Equal("hi"))
})

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var _ = It("hides the headers that a recording blanks", func() {
	for _, name := range []string{
		"Authorization", "Authorization-Next", "Proxy-Authorization", "Bearer-X", "Session", "X-SessionId", "X-Sessid-Y", "Cookie", "Set-Cookie",
		"X-Auth-Token", "X-Client-Secret", "X-Api-Key", "Password", "Passwd", "Pwd", "Accept", "X-Team", "Keys", "Tokens", "Etag",
	} {
		blanked := logger.SanitizeHeaders(http.Header{name: {"a value"}}).Get(name) != "a value"
		Expect(intercept.Credential(name)).To(Equal(blanked), name)
	}
})
