// Copyright (c) 2026 Flanksource Inc
//
// The specs for redirects, client IDs and registration are copied from
// flanksource/mission-control auth/oidc/dcr_test.go, and those for the documents
// from auth/dcr_test.go, at 3cc3f641c5d7a41b85439d90e16e779fca30b66e.

package oauth

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	ginkgo "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestOAuth(t *testing.T) {
	RegisterFailHandler(ginkgo.Fail)
	ginkgo.RunSpecs(t, "OAuth")
}

type answer func(*http.Request) (*http.Response, error)

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) { return a(r) }

var _ = ginkgo.Describe("Redirects", func() {
	for name, uri := range map[string]string{
		"https":                   "https://claude.ai/api/mcp/auth_callback",
		"loopback ipv4 with port": "http://127.0.0.1:33418/callback",
		"loopback ipv6":           "http://[::1]:6274/oauth/callback",
		"localhost":               "http://localhost:6274/oauth/callback",
	} {
		ginkgo.It("accepts "+name, func() {
			got, err := validateRedirectURIs([]string{uri})
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(Equal([]string{uri}))
		})
	}
	for name, uri := range map[string]string{
		"plain http on a public host": "http://evil.com/cb",
		"custom scheme":               "myapp://callback",
		"javascript scheme":           "javascript:alert(1)",
		"fragment":                    "https://evil.com/cb#foo",
		"no host":                     "https:///cb",
		"a name before the host":      "https://claude.ai@evil.com/cb",
	} {
		ginkgo.It("rejects "+name, func() {
			_, err := validateRedirectURIs([]string{uri})
			Expect(err).To(HaveOccurred())
		})
	}
	ginkgo.It("requires at least one, and caps how many", func() {
		_, err := validateRedirectURIs(nil)
		Expect(err).To(HaveOccurred())
		many := make([]string, maxRedirectURIs+1)
		for i := range many {
			many[i] = "https://example.com/cb"
		}
		_, err = validateRedirectURIs(many)
		Expect(err).To(HaveOccurred())
	})
	ginkgo.It("match exactly, but for the port of a loopback address", func() {
		client := Client{RedirectURIs: []string{"https://claude.ai/cb", "http://localhost/callback", "http://127.0.0.1:1/callback"}}
		for uri, allowed := range map[string]bool{
			"https://claude.ai/cb":                true,
			"https://claude.ai/cb?x=1":            false,
			"https://claude.ai:8443/cb":           false,
			"https://claude.ai/cb/":               false,
			"http://localhost:51234/callback":     true,
			"http://127.0.0.1:51234/callback":     true,
			"http://[::1]:51234/callback":         false,
			"http://localhost:51234/other":        false,
			"http://localhost:51234/callback?x=1": false,
			"http://localhost:51234/callback#":    false,
			"https://localhost:51234/callback":    false,
			"http://me@localhost:51234/callback":  false,
			"http://localhost.evil.com/callback":  false,
			"http://evil.com/callback":            false,
			"":                                    false,
		} {
			Expect(client.Redirects(uri)).To(Equal(allowed), uri)
		}
	})
})

var _ = ginkgo.Describe("Registration", func() {
	ginkgo.It("round-trips a client, the same each time", func() {
		client := Client{Name: "Claude", RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"}, IssuedAt: 1700000000, GrantTypes: []string{"authorization_code"}}
		id, err := encodeClientID(client)
		Expect(err).ToNot(HaveOccurred())
		Expect(id).To(HavePrefix(dynamicClientIDPrefix))
		Expect(encodeClientID(client)).To(Equal(id))

		client.ID = id
		Expect(Registered(id)).To(HaveValue(Equal(client)))
	})
	// The encoding is unsigned by design, so the guarantee is not "cannot be
	// forged" but "a forgery can express no more than POST /register would
	// have handed out".
	ginkgo.It("validates again on lookup", func() {
		for _, client := range []Client{
			{Name: "Evil", RedirectURIs: []string{"http://evil.com/cb"}},
			{Name: "Evil", RedirectURIs: []string{"https://evil.com/cb"}, GrantTypes: []string{"password"}},
		} {
			payload, err := json.Marshal(client)
			Expect(err).ToNot(HaveOccurred())
			_, err = Registered(dynamicClientIDPrefix + base64.RawURLEncoding.EncodeToString(payload))
			Expect(err).To(HaveOccurred())
		}
	})
	ginkgo.It("rejects what is not a registered client", func() {
		for _, id := range []string{"", "cli", dynamicClientIDPrefix + strings.Repeat("a", maxClientIDLength), dynamicClientIDPrefix + "!!!not-base64!!!"} {
			_, err := Registered(id)
			Expect(err).To(HaveOccurred())
		}
	})

	register := func(body string) (int, map[string]any) {
		recorder := httptest.NewRecorder()
		Register(recorder, httptest.NewRequest(http.MethodPost, RegistrationPath, strings.NewReader(body)))
		var answer map[string]any
		Expect(json.Unmarshal(recorder.Body.Bytes(), &answer)).To(Succeed())
		return recorder.Code, answer
	}
	ginkgo.It("registers a public client and never issues a secret", func() {
		status, answer := register(`{
			"client_name": "Claude\n\u202e",
			"redirect_uris": ["https://claude.ai/api/mcp/auth_callback"],
			"grant_types": ["authorization_code", "refresh_token", "urn:ietf:params:oauth:grant-type:jwt-bearer"],
			"response_types": ["code"],
			"token_endpoint_auth_method": "none"
		}`)
		Expect(status).To(Equal(http.StatusCreated))
		Expect(answer).ToNot(HaveKey("client_secret"))
		Expect(answer["client_name"]).To(Equal("Claude"))
		Expect(answer["token_endpoint_auth_method"]).To(Equal("none"))
		Expect(answer["grant_types"]).To(ConsistOf("authorization_code", "refresh_token"))

		client, err := Registered(answer["client_id"].(string))
		Expect(err).ToNot(HaveOccurred())
		Expect(client.RedirectURIs).To(ConsistOf("https://claude.ai/api/mcp/auth_callback"))
		Expect(client.MayRefresh()).To(BeTrue())
	})
	for body, code := range map[string]string{
		`{"redirect_uris": ["http://evil.com/cb"]}`:                                                         "invalid_redirect_uri",
		`{"redirect_uris": ["https://example.com/cb"], "token_endpoint_auth_method": "client_secret_post"}`: "invalid_client_metadata",
		`{"redirect_uris": ["https://example.com/cb"], "grant_types": ["implicit"]}`:                        "invalid_client_metadata",
		`{"redirect_uris": ["https://example.com/cb"], "response_types": ["token"]}`:                        "invalid_client_metadata",
		`not json`: "invalid_client_metadata",
	} {
		ginkgo.It("refuses "+body, func() {
			status, answer := register(body)
			Expect(status).To(Equal(http.StatusBadRequest))
			Expect(answer["error"]).To(Equal(code))
		})
	}
})

var _ = ginkgo.Describe("Client documents", func() {
	const id = "https://claude.ai/oauth/client.json"
	const document = `{"client_id": "` + id + `", "client_name": "Claude", "redirect_uris": ["https://claude.ai/cb", "http://localhost/callback"],
		"grant_types": ["authorization_code", "refresh_token"], "token_endpoint_auth_method": "none"}`

	serving := func(status int, header map[string]string, body string) (*Documents, *int) {
		asked := new(int)
		return NewDocuments(answer(func(r *http.Request) (*http.Response, error) {
			*asked++
			recorder := httptest.NewRecorder()
			recorder.Header().Set("Content-Type", "application/json")
			for name, value := range header {
				recorder.Header().Set(name, value)
			}
			recorder.WriteHeader(status)
			_, _ = recorder.WriteString(body)
			return recorder.Result(), nil
		})), asked
	}

	ginkgo.It("describe a client, and are read once while fresh", func(ctx ginkgo.SpecContext) {
		documents, asked := serving(200, nil, document)
		for range 2 {
			client, err := documents.Resolve(ctx, id)
			Expect(err).ToNot(HaveOccurred())
			Expect(client.ID).To(Equal(id))
			Expect(client.Name).To(Equal("Claude"))
			Expect(client.Redirects("http://localhost:3118/callback")).To(BeTrue())
			client.RedirectURIs[0] = "https://evil.com" // the caller's copy
		}
		Expect(*asked).To(Equal(1))

		documents, asked = serving(200, map[string]string{"Cache-Control": "no-store"}, document)
		for range 2 {
			_, err := documents.Resolve(ctx, id)
			Expect(err).ToNot(HaveOccurred())
		}
		Expect(*asked).To(Equal(2))
	})
	for name, given := range map[string]struct {
		Status int
		Header map[string]string
		Body   string
	}{
		"another client's":  {200, nil, strings.Replace(document, id, "https://claude.ai/other.json", 1)},
		"a redirect":        {302, map[string]string{"Location": "https://claude.ai/elsewhere"}, document},
		"a web page":        {200, map[string]string{"Content-Type": "text/html"}, document},
		"too large a one":   {200, nil, document + strings.Repeat(" ", maxClientIDMetadataSize)},
		"one with a secret": {200, nil, strings.Replace(document, `{`, `{"client_secret": "x", `, 1)},
		"one with no name":  {200, nil, strings.Replace(document, `"Claude"`, `"\u200b"`, 1)},
		"broken JSON":       {200, nil, "{"},
	} {
		ginkgo.It("refuses "+name, func(ctx ginkgo.SpecContext) {
			documents, asked := serving(given.Status, given.Header, given.Body)
			_, err := documents.Resolve(ctx, id)
			Expect(err).To(HaveOccurred())
			Expect(*asked).To(Equal(1))
		})
	}
	ginkgo.It("are never asked for at an address that is not public", func(ctx ginkgo.SpecContext) {
		documents, asked := serving(200, nil, document)
		for _, address := range []string{
			"http://claude.ai/client.json", "https://claude.ai", "https://localhost/c", "https://metadata.google.internal/c",
			"https://169.254.169.254/latest", "https://[::1]/c", "https://10.0.0.1/c", "https://[::ffff:10.0.0.1]/c",
			"https://user@claude.ai/c", "https://claude.ai/c#x", "https://claude.ai/a/%2e%2e/c", "cli",
		} {
			_, err := documents.Resolve(ctx, address)
			Expect(err).To(HaveOccurred(), address)
		}
		Expect(*asked).To(BeZero())
	})
	ginkgo.It("are not read from a name that leads to a private address", func(ctx ginkgo.SpecContext) {
		_, err := dialClientMetadata(ctx, "tcp", "localhost:443")
		Expect(err).To(MatchError(ContainSubstring("non-public")))
		for address, public := range map[string]bool{"1.1.1.1": true, "2606:4700::1111": true, "100.64.0.1": false, "::ffff:127.0.0.1": false, "fd00::1": false, "64:ff9b::a00:1": false} {
			Expect(isPublicMetadataAddress(netip.MustParseAddr(address))).To(Equal(public), address)
		}
	})
})

var _ = ginkgo.Describe("The browser", func() {
	const request = "request-1"
	from := func(recorder *httptest.ResponseRecorder) *http.Request {
		next := httptest.NewRequest(http.MethodGet, "/callback", nil)
		for _, cookie := range recorder.Result().Cookies() {
			next.AddCookie(cookie)
		}
		return next
	}
	ginkgo.It("that started a request is the only one to finish it", func() {
		browser := NewBrowser([32]byte{1}, "https://mcp.example.com")
		recorder := httptest.NewRecorder()
		Expect(browser.Start(recorder, request)).To(Succeed())
		cookie := recorder.Result().Cookies()[0]
		Expect(cookie.Name).To(HavePrefix("__Host-"))
		Expect([]any{cookie.HttpOnly, cookie.Secure, cookie.SameSite, cookie.Path, cookie.Domain}).To(Equal([]any{true, true, http.SameSiteLaxMode, "/", ""}))

		Expect(browser.Started(from(recorder), request)).To(Succeed())
		Expect(browser.Started(from(recorder), "request-2")).To(MatchError(ErrNotStarted))
		Expect(browser.Started(httptest.NewRequest(http.MethodGet, "/", nil), request)).To(MatchError(ErrNotStarted))
		Expect(NewBrowser([32]byte{2}, "https://mcp.example.com").Started(from(recorder), request)).To(MatchError(errCookieInvalid))

		// The cookie of one request under the name of another.
		forged := httptest.NewRequest(http.MethodGet, "/", nil)
		forged.AddCookie(&http.Cookie{Name: browser.cookieName("request-2"), Value: cookie.Value})
		Expect(browser.Started(forged, "request-2")).To(MatchError(errCookieInvalid))
	})
	ginkgo.It("has a limited time", func() {
		browser := NewBrowser([32]byte{1}, "https://mcp.example.com")
		browser.ttl = -time.Second
		value, err := browser.sign(request)
		Expect(err).ToNot(HaveOccurred())
		late := httptest.NewRequest(http.MethodGet, "/", nil)
		late.AddCookie(&http.Cookie{Name: browser.cookieName(request), Value: value})
		Expect(browser.Started(late, request)).To(MatchError(errCookieInvalid))
	})
})

var _ = ginkgo.Describe("The documents of the server", func() {
	ginkgo.It("say what clients look for", func() {
		recorder := httptest.NewRecorder()
		CORS(NewServerMetadata("https://mcp.example.com/", false)).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, ServerMetadataPath, nil))
		Expect(recorder.Header().Get("Access-Control-Allow-Origin")).To(Equal("*"))
		Expect(recorder.Header()).ToNot(HaveKey("Access-Control-Allow-Credentials"))
		Expect(recorder.Body.String()).To(MatchJSON(`{
			"issuer": "https://mcp.example.com",
			"authorization_endpoint": "https://mcp.example.com/authorize",
			"token_endpoint": "https://mcp.example.com/token",
			"response_types_supported": ["code"],
			"grant_types_supported": ["authorization_code", "refresh_token"],
			"code_challenge_methods_supported": ["S256"],
			"token_endpoint_auth_methods_supported": ["none"],
			"client_id_metadata_document_supported": true,
			"authorization_response_iss_parameter_supported": true
		}`))
		Expect(NewServerMetadata("https://mcp.example.com", true).RegistrationEndpoint).To(Equal("https://mcp.example.com/register"))
	})
	ginkgo.It("describe each MCP server, and a 401 leads there", func() {
		recorder := httptest.NewRecorder()
		NewResourceMetadata("https://mcp.example.com", "https://mcp.example.com/browser-use/mcp").ServeHTTP(recorder, nil)
		Expect(recorder.Body.String()).To(MatchJSON(`{
			"resource": "https://mcp.example.com/browser-use/mcp",
			"authorization_servers": ["https://mcp.example.com"],
			"bearer_methods_supported": ["header"]
		}`))
		Expect(Challenge("https://mcp.example.com", "/browser-use/mcp")).To(Equal(
			`Bearer resource_metadata="https://mcp.example.com/.well-known/oauth-protected-resource/browser-use/mcp"`))
	})
	ginkgo.It("answer a preflight", func() {
		recorder := httptest.NewRecorder()
		CORS(http.NotFoundHandler()).ServeHTTP(recorder, httptest.NewRequest(http.MethodOptions, TokenPath, nil))
		Expect(recorder.Code).To(Equal(http.StatusNoContent))
		Expect(recorder.Header().Get("Access-Control-Allow-Headers")).To(ContainSubstring("Authorization"))
	})
	ginkgo.It("tie a token to one MCP server", func() {
		const server = "https://mcp.example.com/browser-use/mcp"
		known := func(resource string) bool { return resource == server }
		Expect(Resource(url.Values{"resource": {server}}, known)).To(Equal(server))
		for _, given := range [][]string{nil, {""}, {"https://mcp.example.com/other/mcp"}, {server, server}} {
			_, err := Resource(url.Values{"resource": given}, known)
			Expect(err).To(HaveOccurred())
		}
		Expect(SameResource(url.Values{}, server)).To(Succeed())
		Expect(SameResource(url.Values{"resource": {server}}, server)).To(Succeed())
		Expect(SameResource(url.Values{"resource": {"https://mcp.example.com/other/mcp"}}, server)).ToNot(Succeed())
	})
})
