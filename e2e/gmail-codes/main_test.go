package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestGmailCodes(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Codes from Gmail")
}

const (
	policyFile = "../../examples/access-proxy/gmail-codes.yaml"
	sender     = "login@app.example"
)

// google stands in for Google's sign-in and its MCP server.
type google struct {
	http.RoundTripper
	server *httptest.Server
	// scope is what the person allows, and challenge what their sign-in began with.
	scope, challenge string
	renewals         int
	// sent are the messages to Gmail, and answer makes the result of a search.
	sent   []string
	answer func() string
	stream bool
}

func newGoogle() *google {
	g := &google{scope: readMail}
	g.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			g.token(w, r)
			return
		}
		g.mcp(w, r)
	}))
	g.RoundTripper = g.server.Client().Transport
	return g
}

// RoundTrip has requests for Gmail go to the server of this test.
func (g *google) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "gmailmcp.googleapis.com" {
		r = r.Clone(r.Context())
		r.URL.Host = strings.TrimPrefix(g.server.URL, "https://")
	}
	return g.RoundTripper.RoundTrip(r)
}

func (g *google) token(w http.ResponseWriter, r *http.Request) {
	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		verified := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		if r.PostFormValue("code") != "the-code" || base64.RawURLEncoding.EncodeToString(verified[:]) != g.challenge {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprintf(w, `{"access_token":"first-access","token_type":"Bearer","expires_in":3599,"refresh_token":"1//0keep","scope":%q}`, g.scope)
	case "refresh_token":
		g.renewals++
		if r.PostFormValue("refresh_token") != "1//0keep" || r.PostFormValue("scope") != readMail {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprintf(w, `{"access_token":"access-%d","token_type":"Bearer","expires_in":3599}`, g.renewals)
	}
}

func (g *google) mcp(w http.ResponseWriter, r *http.Request) {
	text, _ := io.ReadAll(r.Body)
	g.sent = append(g.sent, string(text))
	if r.Header.Get("Authorization") != fmt.Sprintf("Bearer access-%d", g.renewals) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var asked struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(text, &asked)
	result := map[string]func() string{
		"initialize": func() string {
			return `{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"gmail","version":"1"}}`
		},
		"tools/list": func() string {
			return `{"tools":[{"name":"send_message","inputSchema":{"type":"object"}},{"name":"search_threads","inputSchema":{"type":"object"},"outputSchema":{"type":"object"}}]}`
		},
		"tools/call": g.answer,
	}[asked.Method]
	if result == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	message := `{"jsonrpc":"2.0","id":1,"result":` + result() + `}`
	if g.stream {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: "+message+"\n\n")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, message)
}

var _ = Describe("codes from a Gmail inbox", func() {
	var (
		g         *google
		directory string
		client    string
	)
	run := func(args ...string) (string, error) {
		var out, log bytes.Buffer
		root := newCommand()
		root.SetArgs(append(args, "--dir", filepath.Join(directory, "hub")))
		root.SetOut(&out)
		root.SetErr(&log)
		err := root.ExecuteContext(context.Background())
		return out.String() + log.String(), err
	}
	// person opens the page that sign-in shows, and comes back from Google with answer.
	person := func(answer url.Values) func(string) {
		return func(page string) {
			defer GinkgoRecover()
			shown, err := url.Parse(page)
			Expect(err).NotTo(HaveOccurred())
			asked := shown.Query()
			g.challenge = asked.Get("code_challenge")
			Expect(asked).To(And(HaveKeyWithValue("scope", []string{readMail}), HaveKeyWithValue("access_type", []string{"offline"}), HaveKeyWithValue("prompt", []string{"consent"})))
			back := func(answer url.Values) int {
				response, err := (&http.Client{Transport: &http.Transport{}}).Get(asked.Get("redirect_uri") + "?" + answer.Encode())
				Expect(err).NotTo(HaveOccurred())
				Expect(response.Body.Close()).To(Succeed())
				return response.StatusCode
			}
			Expect(back(url.Values{"state": {"another"}, "code": {"stolen"}})).To(Equal(http.StatusBadRequest))
			answer.Set("state", asked.Get("state"))
			Expect(back(answer)).To(Equal(http.StatusOK))
		}
	}
	signIn := func(answer url.Values) error {
		GinkgoHelper()
		a, err := readApp(client)
		Expect(err).NotTo(HaveOccurred())
		login, err := a.signIn(context.Background(), person(answer))
		if err != nil {
			return err
		}
		h, err := openHub(context.Background(), filepath.Join(directory, "hub"))
		Expect(err).NotTo(HaveOccurred())
		defer func() { Expect(h.Close()).To(Succeed()) }()
		return h.keep(context.Background(), login)
	}
	message := func(from, subject, snippet string, age time.Duration) map[string]any {
		return map[string]any{"id": "m", "messages": []any{map[string]any{"id": "m", "sender": from, "subject": subject, "snippet": snippet, "date": time.Now().Add(-age).UTC().Format(time.RFC3339)}}}
	}
	threads := func(all ...map[string]any) string {
		text, err := json.Marshal(map[string]any{"threads": all})
		Expect(err).NotTo(HaveOccurred())
		return string(text)
	}
	inText := func(found string) string {
		text, err := json.Marshal(map[string]any{"content": []any{map[string]any{"type": "text", "text": found}}})
		Expect(err).NotTo(HaveOccurred())
		return string(text)
	}

	BeforeEach(func() {
		directory, g = GinkgoT().TempDir(), newGoogle()
		DeferCleanup(g.server.Close)
		before := http.DefaultTransport
		http.DefaultTransport = g
		DeferCleanup(func() { http.DefaultTransport = before })
		client = filepath.Join(directory, "client.json")
		Expect(os.WriteFile(client, fmt.Appendf(nil, `{"installed":{"client_id":"desktop","client_secret":"s3cret","auth_uri":"https://accounts.example.com/auth","token_uri":"%s/token"}}`, g.server.URL), 0o600)).To(Succeed())
	})

	Describe("through the policy", func() {
		BeforeEach(func() { Expect(signIn(url.Values{"code": {"the-code"}})).To(Succeed()) })

		for name, form := range map[string]func(string) string{
			"structured content": func(found string) string {
				return `{"content":[{"type":"text","text":"private"}],"structuredContent":` + found + `}`
			},
			"JSON in a text": inText,
		} {
			for _, stream := range []bool{false, true} {
				It(fmt.Sprintf("gives the recent codes of the sender alone, from %s (as events: %t)", name, stream), func() {
					g.stream = stream
					g.answer = func() string {
						return form(threads(
							message(sender, "Your code", "Use 482913 to sign in. Private note.", time.Minute),
							message(sender, "731264 is your code", "", 2*time.Minute),
							message(sender, "Old", "Use 111111", time.Hour),
							message("bank@other.example", "Bank", "Use 222222", time.Minute),
							message(sender, "Welcome", "No code, order 12345678", time.Minute),
							map[string]any{"id": "empty"},
						))
					}
					said, err := run("try", "--policy", policyFile, "--sender", sender)
					Expect(err).NotTo(HaveOccurred())
					Expect(said).To(And(MatchRegexp(`Tools: +search_threads\n`), MatchRegexp(`Codes: +\[.*"482913".*"731264".*\]`), ContainSubstring("no policy permits this caller to call send_message")))
					Expect(said).NotTo(Or(ContainSubstring("111111"), ContainSubstring("222222"), ContainSubstring("123456"), ContainSubstring("rivate"), ContainSubstring("access-"), ContainSubstring("1//0keep"), ContainSubstring("s3cret")))
				})
			}
		}

		It("has Gmail search for the sender, whatever the agent asked, and nothing sent", func() {
			g.answer = func() string { return inText(`{}`) }
			said, err := run("try", "--policy", policyFile, "--sender", sender)
			Expect(err).NotTo(HaveOccurred())
			Expect(said).To(ContainSubstring("No code came from that sender"))
			Expect(g.sent).To(HaveLen(4))
			Expect(g.sent[3]).To(MatchJSON(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_threads","arguments":{"query":"from:` + sender + ` newer_than:1d","view":"THREAD_VIEW_SUMMARY","pageSize":10}}}`))
			Expect(g.renewals).To(Equal(1))
		})

		DescribeTable("gives nothing of an answer in another form, but says which form it has", func(result string) {
			g.answer = func() string { return result }
			said, err := run("try", "--policy", policyFile, "--sender", sender)
			Expect(err).To(MatchError(ContainSubstring("The form of Gmail's last answer")))
			Expect(said + err.Error()).NotTo(Or(ContainSubstring("482913"), ContainSubstring("private")))
		},
			Entry("text that is no JSON", inText("private 482913")),
			Entry("an error", `{"isError":true,"content":[{"type":"text","text":"private 482913"}]}`),
			Entry("a question to the user", `{"inputRequests":{"message":"private 482913"}}`),
			Entry("a message without a date", inText(`{"threads":[{"messages":[{"sender":"`+sender+`","snippet":"private 482913"}]}]}`)),
		)
	})

	It("takes the place of an earlier login", func() {
		Expect(signIn(url.Values{"code": {"the-code"}})).To(Succeed())
		Expect(signIn(url.Values{"code": {"the-code"}})).To(Succeed())
		g.answer = func() string { return inText(`{}`) }
		_, err := run("try", "--policy", policyFile, "--sender", sender)
		Expect(err).NotTo(HaveOccurred())
	})

	It("keeps no login that cannot read mail, or that was refused", func() {
		Expect(signIn(url.Values{"error": {"access_denied"}})).To(MatchError(ContainSubstring("access_denied")))
		Expect(signIn(url.Values{"code": {"wrong"}})).To(MatchError(ContainSubstring("status 400")))
		g.scope = "openid"
		Expect(signIn(url.Values{"code": {"the-code"}})).To(MatchError(ContainSubstring("tick that box")))
		Expect(filepath.Join(directory, "hub")).NotTo(BeADirectory())
	})

	It("needs a Desktop app client and a plain address", func() {
		Expect(os.WriteFile(client, []byte(`{"web":{"client_id":"a"}}`), 0o600)).To(Succeed())
		_, err := run("sign-in", "--client", client)
		Expect(err).To(MatchError(ContainSubstring("not of a Desktop app")))
		for _, odd := range []string{`a@b.example" OR "`, "Name <a@b.example>", "nobody"} {
			_, err = run("try", "--policy", policyFile, "--sender", odd)
			Expect(err).To(MatchError(ContainSubstring("not a plain email address")))
		}
	})
})
