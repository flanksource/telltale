package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/credential"
)

type gatewayWire func(*http.Request) (*http.Response, error)

func (g gatewayWire) RoundTrip(r *http.Request) (*http.Response, error) { return g(r) }

var _ = Describe("the relay of access exec", func() {
	const at = "https://gateway.example.com/claude"
	var (
		between *relay
		renewed int
		failing error
		lasting time.Duration
		seen    *http.Request
		body    string
	)

	BeforeEach(func() {
		renewed, failing, lasting, seen = 0, nil, 15*time.Minute, nil
		var err error
		between, err = newRelay(func(_ context.Context, role string) (credential.Issued, error) {
			if failing != nil {
				return credential.Issued{}, failing
			}
			renewed++
			return credential.Issued{Role: role, Type: "anthropic", Expires: time.Now().Add(lasting), Data: fmt.Appendf(nil, `{"address":%q,"token":"renewed-%d"}`, at, renewed)}, nil
		}, gatewayWire(func(r *http.Request) (*http.Response, error) {
			text, err := io.ReadAll(r.Body)
			seen, body = r, string(text)
			recorder := httptest.NewRecorder()
			_, _ = recorder.WriteString("answered")
			return recorder.Result(), err
		}))
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(between.close)
	})

	ask := func(session credential.Session, header, value string) (int, string) {
		GinkgoHelper()
		r, err := http.NewRequest(http.MethodPost, session.Address+"/v1/messages?beta=true", strings.NewReader("sent"))
		Expect(err).NotTo(HaveOccurred())
		r.Header.Set(header, value)
		response, err := http.DefaultClient.Do(r)
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = response.Body.Close() }()
		text, err := io.ReadAll(response.Body)
		Expect(err).NotTo(HaveOccurred())
		return response.StatusCode, string(text)
	}

	It("sends on what the command asks, with the gateway's token in place of its own key", func() {
		session := between.add("claude", credential.Session{Address: at, Token: "first"}, time.Now().Add(15*time.Minute))
		Expect(session.Address).To(HavePrefix("http://127.0.0.1:"))
		Expect(session.Token).NotTo(ContainSubstring("first"))
		for header, value := range map[string]string{"Authorization": "Bearer " + session.Token, "X-Api-Key": session.Token} {
			status, text := ask(session, header, value)
			Expect(status).To(Equal(200), text)
			Expect(text).To(Equal("answered"))
			Expect(seen.URL.String()).To(Equal(at + "/v1/messages?beta=true"))
			Expect(seen.Host).To(Equal("gateway.example.com"))
			Expect(seen.Header.Get("Authorization")).To(Equal("Bearer first"))
			Expect(seen.Header).NotTo(HaveKey("X-Api-Key"))
			Expect(body).To(Equal("sent"))
		}
		Expect(renewed).To(BeZero())
	})

	It("takes no other key, and has no other role", func() {
		session := between.add("claude", credential.Session{Address: at, Token: "first"}, time.Now().Add(15*time.Minute))
		status, _ := ask(session, "Authorization", "Bearer first")
		Expect(status).To(Equal(http.StatusUnauthorized))
		session.Address = strings.Replace(session.Address, "claude", "admin", 1)
		status, _ = ask(session, "Authorization", "Bearer "+session.Token)
		Expect(status).To(Equal(http.StatusNotFound))
		Expect(seen).To(BeNil())
	})

	It("renews a session before it ends, once, and refuses clearly when the role is over", func() {
		session := between.add("claude", credential.Session{Address: at, Token: "first"}, time.Now().Add(time.Minute))
		key := "Bearer " + session.Token
		for range 2 {
			status, _ := ask(session, "Authorization", key)
			Expect(status).To(Equal(200))
			Expect(seen.Header.Get("Authorization")).To(Equal("Bearer renewed-1"))
		}

		session = between.add("claude", credential.Session{Address: at, Token: "last"}, time.Now().Add(time.Minute))
		failing = errors.New("it is revoked")
		status, _ := ask(session, "Authorization", key)
		Expect(status).To(Equal(200))
		Expect(seen.Header.Get("Authorization")).To(Equal("Bearer last"), "what is left of it")

		seen = nil
		session = between.add("claude", credential.Session{Address: at, Token: "over"}, time.Now())
		status, text := ask(session, "Authorization", key)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(text).To(ContainSubstring("the role claude is over, or could not be renewed: it is revoked"))
		Expect(seen).To(BeNil())
	})

	It("does not follow the broker to another gateway", func() {
		session := between.add("claude", credential.Session{Address: "https://before.example.com/claude", Token: "first"}, time.Now())
		status, text := ask(session, "Authorization", "Bearer "+session.Token)
		Expect(status).To(Equal(http.StatusForbidden))
		Expect(text).To(ContainSubstring("another gateway"))
	})

	It("gives each type of role its variables, and refuses a gateway in the clear", func() {
		issued := func(kind, address string) credential.Issued {
			return credential.Issued{Role: "r", Type: kind, Expires: time.Now().Add(time.Minute), Data: fmt.Appendf(nil, `{"address":%q,"token":"t","account":"a"}`, address)}
		}
		for kind, want := range map[string]map[string]string{
			"anthropic":  {"ANTHROPIC_BASE_URL": "https://g/r", "ANTHROPIC_AUTH_TOKEN": "t"},
			"openai":     {"OPENAI_BASE_URL": "https://g/r/v1", "OPENAI_API_KEY": "t", "CODEX_API_KEY": "t"},
			"cloudflare": {"CLOUDFLARE_API_BASE_URL": "https://g/r/client/v4", "CLOUDFLARE_API_TOKEN": "t", "CLOUDFLARE_ACCOUNT_ID": "a"},
			"http":       {"BILLING_URL": "https://g/r", "BILLING_TOKEN": "t"},
			"mcp":        {"BILLING_URL": "https://g/r/mcp", "BILLING_TOKEN": "t"},
		} {
			options := credential.Options{}
			if kind == "http" || kind == "mcp" {
				options.Variables = map[string]string{"r": "BILLING"}
			}
			made, err := install([]credential.Issued{issued(kind, "https://g/r")}, options)
			Expect(err).NotTo(HaveOccurred(), kind)
			Expect(made.set).To(Equal(want), kind)
			Expect(install([]credential.Issued{issued(kind, "http://g/r")}, options)).Error().To(MatchError(ContainSubstring("used safely")), kind)
		}
	})

	It("gives a command the relay and never the gateway's token, until the command ends", func() {
		var out bytes.Buffer
		cmd := newAccessCommand(accessSignIn{})
		cmd.SetContext(context.Background())
		cmd.SetOut(&out)
		cmd.SetErr(GinkgoWriter)
		one := credential.Issued{Role: "claude", Type: "anthropic", Expires: time.Now().Add(15 * time.Minute), Data: fmt.Appendf(nil, `{"address":%q,"token":"the-token"}`, at)}
		options := credential.Options{Relay: func(role string, session credential.Session) (credential.Session, error) {
			return between.add(role, session, one.Expires), nil
		}}
		Expect(runWith(cmd, []credential.Issued{one}, options, []string{"/bin/sh", "-c", `env; curl -s -H "Authorization: Bearer $ANTHROPIC_AUTH_TOKEN" -d sent "$ANTHROPIC_BASE_URL/v1/messages"`})).To(Succeed())
		Expect(out.String()).To(And(HaveSuffix("answered"), Not(ContainSubstring("the-token"))))
		Expect(seen.Header.Get("Authorization")).To(Equal("Bearer the-token"))
	})
})
