package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/oauth2"

	"github.com/flanksource/telltale/internal/accesssetup"
)

var _ = Describe("access cloudflare-token create", func() {
	const tokens, secrets = "/accounts/acc/tokens", "/accounts/acc/secrets_store/stores/sto/secrets"
	var (
		said    bytes.Buffer
		calls   []string
		bodies  map[string]string
		answers map[string]any
		refused map[string]bool
		scopes  string
		refusal url.Values
		wrong   string // what the browser changes in the state
		pending int    // how often the new token does not work yet
		setup   accessSetup
	)

	BeforeEach(func() {
		said.Reset()
		GinkgoT().Setenv("CLOUDFLARE_API_TOKEN", "")
		calls, bodies, refused, pending = nil, map[string]string{}, map[string]bool{}, 1
		scopes, refusal, wrong = "", nil, ""
		challenge := ""
		web := http.NewServeMux()
		web.HandleFunc("GET /oauth2/auth", func(w http.ResponseWriter, r *http.Request) {
			query := r.URL.Query()
			scopes, challenge = query.Get("scope"), query.Get("code_challenge")
			back := url.Values{"code": {"the-code"}}
			if refusal != nil {
				back = refusal
			}
			back.Set("state", query.Get("state")+wrong)
			http.Redirect(w, r, query.Get("redirect_uri")+"?"+back.Encode(), http.StatusFound)
		})
		web.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			Expect(r.FormValue("code")).To(Equal("the-code"))
			Expect(r.FormValue("client_id")).To(Equal("the-client"))
			Expect(oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier"))).To(Equal(challenge))
			answerJSON(w, http.StatusOK, map[string]any{"access_token": "the-login", "token_type": "bearer", "expires_in": 3600})
		})
		web.HandleFunc("POST /oauth2/revoke", func(_ http.ResponseWriter, r *http.Request) {
			calls = append(calls, "revoke "+r.FormValue("token"))
		})
		dash := httptest.NewServer(web)
		DeferCleanup(dash.Close)
		answers = map[string]any{
			"GET " + tokens + "/permission_groups": []map[string]any{
				{"id": "g1", "name": "DNS Write", "scopes": []string{"com.cloudflare.api.account.zone"}}, {"id": "g2", "name": "DNS Read", "scopes": []string{"com.cloudflare.api.account.zone"}},
				{"id": "g3", "name": "Twice Read"}, {"id": "g4", "name": "Twice Read"}, {"id": "g5", "name": "Bucket Read", "scopes": []string{"com.cloudflare.edge.r2.bucket"}},
				{"id": "g6", "name": "Workers Scripts Write", "scopes": []string{"com.cloudflare.api.account"}},
			},
			"POST " + tokens:            map[string]string{"id": "t1", "value": "the-new-token"},
			"GET " + tokens + "/verify": map[string]string{"id": "t1", "status": "active"},
			"GET " + secrets:            []map[string]string{{"id": "s1", "name": "other"}},
		}
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			call, status := r.Method+" "+r.URL.Path, http.StatusOK
			calls = append(calls, call)
			var body bytes.Buffer
			_, err := body.ReadFrom(r.Body)
			Expect(err).NotTo(HaveOccurred())
			bodies[call] = body.String()
			if os.Getenv("CLOUDFLARE_API_TOKEN") != "" {
				Expect(scopes).To(BeEmpty(), "nobody signs in")
			}
			bearer := "Bearer the-login"
			if call == "GET "+tokens+"/verify" {
				bearer = "Bearer the-new-token"
				if pending--; pending >= 0 {
					status = http.StatusUnauthorized
				}
			}
			Expect(r.Header.Get("Authorization")).To(Equal(bearer))
			if refused[call] {
				status = http.StatusForbidden
			}
			answerJSON(w, status, map[string]any{"success": status == http.StatusOK, "errors": []any{}, "result": answers[call]})
		}))
		DeferCleanup(api.Close)
		setup = accessSetup{
			cloudflare: accesssetup.Cloudflare{Endpoint: api.URL, Poll: time.Millisecond},
			login: accesssetup.CloudflareLogin{Web: dash.URL, Listen: "localhost:0", Transport: http.DefaultTransport, Browse: func(page string) error {
				answer, err := http.Get(page)
				if err != nil {
					return err
				}
				return answer.Body.Close()
			}},
		}
	})

	run := func(args ...string) error {
		cmd := setup.cloudflareToken()
		cmd.SetContext(context.Background())
		cmd.SetOut(&said)
		cmd.SetErr(&said)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(append([]string{"--client-id", "the-client", "--account", "acc", "--zone", "zon", "--name", "gateway", "--store", "sto", "--secret", "dns"}, args...))
		return cmd.Execute()
	}
	day := func() string { return time.Now().AddDate(0, 0, 365).UTC().Format(time.DateOnly) }

	It("only says what it would do", func() {
		Expect(run("--permission", "DNS Write")).To(Succeed())
		Expect(said.String()).To(And(ContainSubstring(`"gateway `+day()+`" with DNS Write for the account acc, and of its zones only for zon`), ContainSubstring("for account-api-tokens.write, dns.write, secrets-store.write"), ContainSubstring("Nothing was changed")))
		Expect(calls).To(BeEmpty())
	})

	DescribeTable("stores a token that works, and nobody sees it", func(change func(), stored, body string) {
		change()
		Expect(run("--permission", "DNS Write", "--apply")).To(Succeed())
		var made map[string]any
		Expect(json.Unmarshal([]byte(bodies["POST "+tokens]), &made)).To(Succeed())
		Expect(made).To(And(HaveKeyWithValue("name", "gateway "+day()), HaveKeyWithValue("expires_on", HavePrefix(day())), HaveKeyWithValue("policies", []any{
			map[string]any{"effect": "allow", "permission_groups": []any{map[string]any{"id": "g1"}}, "resources": map[string]any{"com.cloudflare.api.account.zone.zon": "*"}},
		})))
		Expect(calls).To(ContainElement(stored))
		if os.Getenv("CLOUDFLARE_API_TOKEN") == "" {
			Expect(scopes).To(Equal("account-api-tokens.write dns.write secrets-store.write"))
			Expect(calls[len(calls)-1]).To(Equal("revoke the-login"))
		} else {
			Expect(calls).NotTo(ContainElement(HavePrefix("revoke")))
		}
		Expect(bodies[stored]).To(MatchJSON(body))
		Expect(said.String()).To(And(ContainSubstring("is stored as dns"), Not(ContainSubstring("the-new-token")), Not(ContainSubstring("the-login"))))
	},
		Entry("under a new name", func() {}, "POST "+secrets, `[{"name":"dns","value":"the-new-token","scopes":["workers"]}]`),
		Entry("in place of an old one", func() { answers["GET "+secrets] = []map[string]string{{"id": "s2", "name": "dns"}} }, "PATCH "+secrets+"/s2", `{"value":"the-new-token"}`),
		Entry("with a token of the environment, without a browser", func() {
			GinkgoT().Setenv("CLOUDFLARE_API_TOKEN", "the-login")
			setup.login = accesssetup.CloudflareLogin{}
		}, "POST "+secrets, `[{"name":"dns","value":"the-new-token","scopes":["workers"]}]`),
	)

	DescribeTable("leaves no token behind that it could not store", func(change func(), problem string) {
		change()
		Expect(run("--permission", "DNS Write", "--apply")).To(MatchError(And(ContainSubstring(problem), ContainSubstring("is deleted again"), Not(ContainSubstring("the-new-token")))))
		Expect(calls[len(calls)-2:]).To(Equal([]string{"DELETE " + tokens + "/t1", "revoke the-login"}))
	},
		Entry("because the store refuses it", func() { refused["POST "+secrets] = true }, "403"),
		Entry("because it does not work", func() { pending = 100 }, "the new token does not work"),
		Entry("because it is not active", func() { answers["GET "+tokens+"/verify"] = map[string]string{"status": "disabled"} }, `its status is "disabled"`),
	)

	It("says which token is left if that cannot be deleted either", func() {
		refused["POST "+secrets], refused["DELETE "+tokens+"/t1"] = true, true
		Expect(run("--permission", "DNS Write", "--apply")).To(MatchError(ContainSubstring(`the token "gateway ` + day() + `" was not stored and is still there`)))
	})

	DescribeTable("makes nothing", func(change func(), permission, problem string) {
		change()
		Expect(run("--permission", permission, "--apply")).To(MatchError(ContainSubstring(problem)))
		Expect(strings.Join(calls, "\n")).NotTo(ContainSubstring("POST"))
	},
		Entry("without a permission of that name", func() {}, "DNS Wrte", "0 permissions named"),
		Entry("when the name says too little", func() {}, "Twice Read", "2 permissions named"),
		Entry("when the login cannot see the store", func() { refused["GET "+secrets] = true }, "DNS Write", "look into the Secrets Store sto"),
		Entry("for another kind of resource", func() {}, "Bucket Read", "neither accounts nor zones"),
		Entry("without a word for what is allowed", func() {}, "DNS", `is not as in "DNS Write"`),
		Entry("with an empty scope", func() {}, "DNS Write=", `is not as in "DNS Write"`),
		Entry("when the client lacks a scope", func() {
			refusal = url.Values{"error": {"invalid_scope"}, "error_description": {"Not allowed to request scope 'dns.write'."}}
		}, "DNS Write", "scope 'dns.write'. Add the scope to the OAuth client the-client"),
		Entry("when the person refuses", func() { refusal = url.Values{"error": {"access_denied"}} }, "DNS Write", "refuses the login: access_denied"),
	)

	It("gives each permission what it is for, and asks for its scope", func() {
		Expect(run("--permission", "Workers Scripts Write=other.scope", "--permission", "DNS Write", "--apply")).To(Succeed())
		Expect(scopes).To(Equal("account-api-tokens.write dns.write other.scope secrets-store.write"))
		var made struct{ Policies json.RawMessage }
		Expect(json.Unmarshal([]byte(bodies["POST "+tokens]), &made)).To(Succeed())
		Expect(made.Policies).To(MatchJSON(`[
			{"effect":"allow","permission_groups":[{"id":"g6"}],"resources":{"com.cloudflare.api.account.acc":"*"}},
			{"effect":"allow","permission_groups":[{"id":"g1"}],"resources":{"com.cloudflare.api.account.zone.zon":"*"}}]`))
	})

	It("needs a zone for a permission of zones", func() {
		Expect(run("--zone", "", "--permission", "DNS Write", "--apply")).To(MatchError(ContainSubstring("say which with --zone")))
	})

	It("does not take the answer of another page", func() {
		wrong = "x"
		ctx, stop := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer stop()
		_, _, err := func() (string, func(), error) {
			login := setup.login
			login.Tell = func(string, ...any) {}
			return login.SignIn(ctx, "the-client", []string{"dns.write"})
		}()
		Expect(err).To(MatchError(ContainSubstring("wait for the login at Cloudflare")))
	})

	DescribeTable("finds the scope of a permission", func(text, name, scope string) {
		Expect(accesssetup.ParsePermission(text)).To(Equal(accesssetup.Permission{Name: name, Scope: scope}))
	},
		Entry(nil, "DNS Write", "DNS Write", "dns.write"),
		Entry(nil, "Workers KV Storage Write", "Workers KV Storage Write", "workers-kv-storage.write"),
		Entry(nil, "Cache Purge", "Cache Purge", "cache.purge"),
		Entry(nil, "Pages Write=pages.write", "Pages Write", "pages.write"),
	)
})
