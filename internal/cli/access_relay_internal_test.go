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
	"sync"
	"sync/atomic"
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

	Describe("where the gateway has other rules than its token", func() {
		const refusal = `{"type":"error","error":{"type":"telltale_error","code":"rules_changed","message":"other rules"}}`
		var (
			takes func(token string) bool
			sent  []string // the token and the body of each request to the gateway
			told  string
		)
		BeforeEach(func() {
			sent, told = nil, refusal
			takes = func(token string) bool { return token != "first" }
			between.transport = gatewayWire(func(r *http.Request) (*http.Response, error) {
				text, err := io.ReadAll(r.Body)
				if err != nil {
					return nil, err
				}
				token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				sent = append(sent, token+" "+string(text[:min(len(text), 10)]))
				recorder := httptest.NewRecorder()
				if !takes(token) {
					recorder.WriteHeader(http.StatusForbidden)
					_, _ = recorder.WriteString(told)
					return recorder.Result(), nil
				}
				_, _ = recorder.WriteString("answered")
				return recorder.Result(), nil
			})
		})
		start := func() credential.Session {
			return between.add("claude", credential.Session{Address: at, Token: "first"}, time.Now().Add(15*time.Minute))
		}

		It("gets another once, sends the same request again, and goes on with that token", func() {
			session := start()
			for range 2 {
				status, text := ask(session, "Authorization", "Bearer "+session.Token)
				Expect(status).To(Equal(200), text)
				Expect(text).To(Equal("answered"))
			}
			Expect(sent).To(Equal([]string{"first sent", "renewed-1 sent", "renewed-1 sent"}))
			Expect(renewed).To(Equal(1))
		})

		It("passes the refusal on where another token is refused too, and does not ask the broker for each request", func() {
			takes = func(string) bool { return false }
			session := start()
			for range 3 {
				status, text := ask(session, "Authorization", "Bearer "+session.Token)
				Expect(status).To(Equal(http.StatusForbidden))
				Expect(text).To(MatchJSON(refusal))
			}
			Expect(sent).To(Equal([]string{"first sent", "renewed-1 sent", "renewed-1 sent", "renewed-1 sent"}))
			Expect(renewed).To(Equal(1))
		})

		It("passes the refusal on where the broker gives no other", func() {
			asked := 0
			between.renew = func(context.Context, string) (credential.Issued, error) {
				asked++
				return credential.Issued{}, errors.New("it is revoked")
			}
			session := start()
			for range 2 {
				status, text := ask(session, "Authorization", "Bearer "+session.Token)
				Expect(status).To(Equal(http.StatusForbidden))
				Expect(text).To(MatchJSON(refusal))
			}
			Expect(sent).To(Equal([]string{"first sent", "first sent"}))
			Expect(asked).To(Equal(1))
		})

		It("sends no request again that was refused for another reason, or whose service answers something like it", func() {
			for _, other := range []string{
				`{"type":"error","error":{"type":"telltale_error","message":"no rule permits it"}}`,
				`{"type":"error","error":{"type":"permission_error","code":"rules_changed","message":"x"}}`,
				`rules_changed`,
			} {
				told, sent = other, nil
				session := start()
				status, text := ask(session, "Authorization", "Bearer "+session.Token)
				Expect(status).To(Equal(http.StatusForbidden))
				Expect(text).To(Equal(other))
				Expect(sent).To(HaveLen(1), other)
			}
			Expect(renewed).To(BeZero())
		})

		DescribeTable("does not send again what it did not keep, and has another token for the next request", func(body func() io.Reader) {
			session := start()
			r, err := http.NewRequest(http.MethodPost, session.Address+"/v1/files", body())
			Expect(err).NotTo(HaveOccurred())
			r.Header.Set("Authorization", "Bearer "+session.Token)
			response, err := http.DefaultClient.Do(r)
			Expect(err).NotTo(HaveOccurred())
			Expect(response.Body.Close()).To(Succeed())
			Expect(response.StatusCode).To(Equal(http.StatusForbidden))
			Expect(sent).To(Equal([]string{"first aaaaaaaaaa"}))
			status, _ := ask(session, "Authorization", "Bearer "+session.Token)
			Expect(status).To(Equal(200))
			Expect(sent[1:]).To(Equal([]string{"renewed-1 sent"}))
			Expect(renewed).To(Equal(1))
		},
			Entry("since it is long", func() io.Reader { return strings.NewReader(strings.Repeat("a", maxReplayed+1)) }),
			Entry("since it came as a stream", func() io.Reader { return io.MultiReader(strings.NewReader("aaaaaaaaaaaa")) }),
		)

		It("gets one for all requests that were refused at the same time", func() {
			session := start()
			var waiting sync.WaitGroup
			together := make(chan struct{})
			var arrived atomic.Int32
			between.transport = gatewayWire(func(r *http.Request) (*http.Response, error) {
				recorder := httptest.NewRecorder()
				if r.Header.Get("Authorization") == "Bearer first" {
					if arrived.Add(1) == 10 {
						close(together)
					}
					<-together
					recorder.WriteHeader(http.StatusForbidden)
					_, _ = recorder.WriteString(refusal)
				}
				return recorder.Result(), nil
			})
			for range 10 {
				waiting.Go(func() {
					defer GinkgoRecover()
					status, text := ask(session, "Authorization", "Bearer "+session.Token)
					Expect(status).To(Equal(200), text)
				})
			}
			waiting.Wait()
			Expect(renewed).To(Equal(1))
		})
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
