package policy_test

import (
	"fmt"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

var _ = Describe("a list of digests to sign", func() {
	first, second := strings.Repeat("ab", 32), strings.Repeat("cd", 32)

	It("is what shasum -a 256 prints", func() {
		for _, list := range []string{first + "  bin/app (arm64)\n" + second + " *app.zip\n", first + "  bin/app (arm64)\n" + second + "  app.zip"} {
			Expect(policy.ParseDigests(list)).To(Equal([]policy.Digest{
				{Name: "bin/app (arm64)", SHA256: [32]byte([]byte(strings.Repeat("\xab", 32)))}, {Name: "app.zip", SHA256: [32]byte([]byte(strings.Repeat("\xcd", 32)))},
			}))
		}
	})

	DescribeTable("is refused", func(list, why string) {
		_, err := policy.ParseDigests(list)
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("without a digest", "", "no digest"),
		Entry("with only an end of line", "\n", "line 1"),
		Entry("with an empty line", first+"  a\n\n"+second+"  b", "line 2"),
		Entry("with a short digest", "abcd  a", "line 1"),
		Entry("with a digest in capitals, which a rule would not match", strings.ToUpper(first)+"  a", "line 1"),
		Entry("without a name", first, "line 1"),
		Entry("with two of a name", first+"  a\n"+second+"  a", `two digests are named "a"`),
		Entry("with a name that turns the text around", first+"  a\u202egpj.exe", "line 1"),
		Entry("with a name that moves the cursor", first+"  a\x1b[2K", "line 1"),
		Entry("with a line that Windows ended", first+"  a\r\n", "line 1"),
		Entry("with too many", func() string {
			var list strings.Builder
			for i := range policy.MostDigests + 1 {
				fmt.Fprintf(&list, "%s  file-%d\n", first, i)
			}
			return list.String()
		}(), "257 digests, and 256 at most"),
	)

	It("is checked before anybody is asked to approve it", func() {
		o := &policy.Operation{Name: "sign-files", Kind: policy.SignBatch, Policy: `@id("files") permit (principal, action == Action::"vault:sign-files", resource) when { context.digests like "*  app.zip*" };`}
		ask := func(input map[string]any) error {
			_, err := o.Authorize(&identity.Caller{Provider: "acme", Subject: "deploy-job", Claims: jwt.MapClaims{}}, "release-key", input)
			return err
		}
		Expect(ask(map[string]any{"digests": first + "  app.zip"})).To(Succeed())
		Expect(ask(map[string]any{"digests": first + "  other.zip"})).To(MatchError(ContainSubstring("no rule of operation sign-files permits it")))
		Expect(ask(map[string]any{"digests": "abcd  app.zip"})).To(MatchError(ContainSubstring("digests: line 1")))
		Expect(ask(map[string]any{"digests": []any{first}})).To(MatchError(ContainSubstring("the request needs digests")))
		Expect(ask(map[string]any{"digests": first + "  app.zip", "sha256": second})).To(MatchError(ContainSubstring("takes only digests")))
	})
})
