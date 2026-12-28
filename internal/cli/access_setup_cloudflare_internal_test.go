package cli

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/internal/accesssetup"
)

// Stands in for cf and Wrangler: it writes down what it is asked, and answers as they do.
const fakeCloudflare = `#!/bin/sh
tool=$1; shift
input=; [ "$tool" = wrangler ] && input=$(cat)
echo "$tool $* <$input> ${CLOUDFLARE_API_TOKEN-none} $CLOUDFLARE_ACCOUNT_ID" | sed 's/telltale-setup-[0-9]*/PROFILE/' >> "$FAKE_CALLS"
case "$tool $*" in *"$FAKE_FAILS"*) echo "refused: $input" >&2; exit 1;; esac
case "$*" in
  *permission-groups*) echo '{"result":[{"id":"g1","name":"DNS Write","is_selectable":true},{"id":"g2","name":"DNS Read"},{"id":"g3","name":"Old","is_selectable":false}]}';;
  *"tokens create"*) echo '{"id":"t1","value":"the-new-token"}';;
  *"secrets list"*) echo "$FAKE_SECRETS";;
esac
`

var _ = Describe("access cloudflare-token create", func() {
	var said bytes.Buffer
	var calls string
	var refuses int
	var setup accessSetup

	BeforeEach(func() {
		said.Reset()
		directory := GinkgoT().TempDir()
		tool := filepath.Join(directory, "tool")
		Expect(os.WriteFile(tool, []byte(fakeCloudflare), 0o700)).To(Succeed())
		calls = filepath.Join(directory, "calls")
		for name, value := range map[string]string{"FAKE_CALLS": calls, "FAKE_FAILS": "nothing fails", "FAKE_SECRETS": "[]", "CLOUDFLARE_API_TOKEN": "of-the-environment"} {
			GinkgoT().Setenv(name, value)
		}
		refuses = 1
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if refuses--; refuses >= 0 || r.URL.Path != "/accounts/acc/tokens/verify" || r.Header.Get("Authorization") != "Bearer the-new-token" {
				w.WriteHeader(http.StatusForbidden)
			}
		}))
		DeferCleanup(api.Close)
		setup = accessSetup{cloudflare: accesssetup.Cloudflare{CF: []string{tool, "cf"}, Wrangler: []string{tool, "wrangler"}, API: api.URL, Transport: http.DefaultTransport, Poll: time.Millisecond}}
	})

	run := func(args ...string) error {
		cmd := setup.cloudflareToken()
		cmd.SetContext(context.Background())
		cmd.SetOut(&said)
		cmd.SetErr(&said)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(append([]string{"--account", "acc", "--zone", "zon", "--scope", "dns.write", "--name", "gateway", "--store", "sto", "--secret", "dns"}, args...))
		return cmd.Execute()
	}
	called := func() []string {
		data, err := os.ReadFile(calls)
		if os.IsNotExist(err) {
			return nil
		}
		Expect(err).NotTo(HaveOccurred())
		return strings.Split(strings.TrimSpace(string(data)), "\n")
	}
	day := func() string { return time.Now().AddDate(0, 0, 365).UTC().Format(time.DateOnly) }

	It("only says what it would do", func() {
		Expect(run("--permission", "DNS Write")).To(Succeed())
		Expect(said.String()).To(And(ContainSubstring(`"gateway `+day()+`" with DNS Write for the zone zon alone`), ContainSubstring("Nothing was changed")))
		Expect(called()).To(BeEmpty())
	})

	DescribeTable("stores a token that works, and nobody sees it", func(secrets, target string) {
		GinkgoT().Setenv("FAKE_SECRETS", secrets)
		Expect(run("--permission", "DNS Write", "--apply")).To(Succeed())
		all := called()
		Expect(all).To(HaveLen(6))
		Expect(all[0]).To(Equal("cf auth create PROFILE --scopes account_api_tokens:create secrets_store:write dns.write <> none acc"))
		Expect(all[3]).To(And(HavePrefix(`cf accounts tokens create --body {"expires_on":"`+day()), ContainSubstring(`"name":"gateway `+day()+`"`),
			ContainSubstring(`"policies":[{"effect":"allow","permission_groups":[{"id":"g1"}],"resources":{"com.cloudflare.api.account.zone.zon":"*"}}]`)))
		Expect(all[4]).To(Equal("wrangler secrets-store secret " + target + " --scopes workers --remote <the-new-token> none acc"))
		Expect(all[5]).To(Equal("cf auth delete PROFILE <> none acc"))
		Expect(said.String()).To(And(ContainSubstring("is stored as dns"), Not(ContainSubstring("the-new-token"))))
	},
		Entry("under a new name", `[{"id":"s1","name":"other"}]`, "create sto --name dns"),
		Entry("in place of an old one", `[{"id":"s1","name":"other"},{"id":"s2","name":"dns"}]`, "update sto --secret-id s2"),
	)

	DescribeTable("leaves no token behind that it could not store", func(change func(), problem string) {
		change()
		err := run("--permission", "DNS Write", "--apply")
		Expect(err).To(MatchError(And(ContainSubstring(problem), Not(ContainSubstring("the-new-token")))))
		all := called()
		Expect(all[len(all)-2:]).To(HaveExactElements(HavePrefix("cf accounts tokens delete t1 --force"), HavePrefix("cf auth delete PROFILE")))
	},
		Entry("because the store refuses it", func() { GinkgoT().Setenv("FAKE_FAILS", "wrangler secrets-store") }, "is deleted again"),
		Entry("because it does not work", func() { refuses = 100 }, "the new token does not work"),
	)

	It("says which token is left if that cannot be deleted either", func() {
		refuses = 100
		GinkgoT().Setenv("FAKE_FAILS", "tokens delete")
		Expect(run("--permission", "DNS Write", "--apply")).To(MatchError(ContainSubstring(`the token "gateway ` + day() + `" was not stored and is still there`)))
	})

	DescribeTable("makes nothing without a permission of that name", func(name string) {
		Expect(run("--permission", name, "--apply")).To(MatchError(ContainSubstring("0 permissions named")))
		Expect(strings.Join(called(), "\n")).To(And(Not(ContainSubstring("tokens create")), ContainSubstring("auth delete PROFILE")))
	},
		Entry("at all", "DNS Wrte"),
		Entry("that can be given", "Old"),
	)

	It("removes the login also if signing in fails", func() {
		GinkgoT().Setenv("FAKE_FAILS", "auth create")
		Expect(run("--permission", "DNS Write", "--apply")).To(MatchError(ContainSubstring("sign in to Cloudflare")))
		Expect(called()).To(HaveLen(2))
	})
})
