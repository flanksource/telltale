package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"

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
		pending int // how often the new token does not work yet
		setup   accessSetup
	)

	BeforeEach(func() {
		said.Reset()
		GinkgoT().Setenv("CLOUDFLARE_API_TOKEN", "")
		calls, bodies, refused, pending = nil, map[string]string{}, map[string]bool{}, 1
		answers = map[string]any{
			"GET " + tokens + "/permission_groups": []map[string]any{{"id": "g1", "name": "DNS Write"}, {"id": "g2", "name": "DNS Read"}, {"id": "g3", "name": "Twice"}, {"id": "g4", "name": "Twice"}},
			"POST " + tokens:                       map[string]string{"id": "t1", "value": "the-new-token"},
			"GET " + tokens + "/verify":            map[string]string{"id": "t1", "status": "active"},
			"GET " + secrets:                       []map[string]string{{"id": "s1", "name": "other"}},
		}
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer GinkgoRecover()
			call, status := r.Method+" "+r.URL.Path, http.StatusOK
			calls = append(calls, call)
			var body bytes.Buffer
			_, err := body.ReadFrom(r.Body)
			Expect(err).NotTo(HaveOccurred())
			bodies[call] = body.String()
			bearer := "Bearer the-setup-token"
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
			ask:        func(*cobra.Command, string) (string, error) { return "the-setup-token\n", nil },
		}
	})

	run := func(args ...string) error {
		cmd := setup.cloudflareToken()
		cmd.SetContext(context.Background())
		cmd.SetOut(&said)
		cmd.SetErr(&said)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(append([]string{"--account", "acc", "--zone", "zon", "--name", "gateway", "--store", "sto", "--secret", "dns"}, args...))
		return cmd.Execute()
	}
	day := func() string { return time.Now().AddDate(0, 0, 365).UTC().Format(time.DateOnly) }

	It("only says what it would do", func() {
		Expect(run("--permission", "DNS Write")).To(Succeed())
		Expect(said.String()).To(And(ContainSubstring(`"gateway `+day()+`" with DNS Write for the zone zon alone`), ContainSubstring("Nothing was changed")))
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
		Expect(calls[len(calls)-1]).To(Equal(stored))
		Expect(bodies[stored]).To(MatchJSON(body))
		Expect(said.String()).To(And(ContainSubstring("Delete the setup token now"), Not(ContainSubstring("the-new-token")), Not(ContainSubstring("the-setup-token"))))
	},
		Entry("under a new name", func() {}, "POST "+secrets, `[{"name":"dns","value":"the-new-token","scopes":["workers"]}]`),
		Entry("in place of an old one", func() { answers["GET "+secrets] = []map[string]string{{"id": "s2", "name": "dns"}} }, "PATCH "+secrets+"/s2", `{"value":"the-new-token"}`),
		Entry("with a setup token of the environment", func() {
			GinkgoT().Setenv("CLOUDFLARE_API_TOKEN", "the-setup-token")
			setup.ask = nil
		}, "POST "+secrets, `[{"name":"dns","value":"the-new-token","scopes":["workers"]}]`),
	)

	DescribeTable("leaves no token behind that it could not store", func(change func(), problem string) {
		change()
		Expect(run("--permission", "DNS Write", "--apply")).To(MatchError(And(ContainSubstring(problem), ContainSubstring("is deleted again"), Not(ContainSubstring("the-new-token")))))
		Expect(calls[len(calls)-1]).To(Equal("DELETE " + tokens + "/t1"))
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
		Entry("when the name says too little", func() {}, "Twice", "2 permissions named"),
		Entry("when the setup token cannot see the store", func() { refused["GET "+secrets] = true }, "DNS Write", "look into the Secrets Store sto"),
		Entry("without a setup token", func() { setup.ask = func(*cobra.Command, string) (string, error) { return " ", nil } }, "DNS Write", "there is no setup token"),
	)
})
