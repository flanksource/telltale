package policy_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

func TestPolicy(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault policy")
}

var parties = map[string]policy.Party{
	"alice-iphone": {Organization: "acme", Person: "alice"}, "alice-mac": {Organization: "acme", Person: "alice"}, "bob-iphone": {Organization: "acme", Person: "bob"},
	"carol-iphone": {Organization: "partner", Person: "carol"}, "dan-mac": {Organization: "partner", Person: "dan"},
	"acme-aws-1": {Organization: "acme", Provider: "aws"}, "acme-aws-2": {Organization: "acme", Provider: "aws"}, "partner-aws": {Organization: "partner", Provider: "aws"},
	"partner-gcp": {Organization: "partner", Provider: "gcp"},
	"bob-mac":     {Organization: "acme", Person: "bob"}, "bob-tablet": {Organization: "acme", Person: "bob"}, "bob-watch": {Organization: "acme", Person: "bob"}, "erin-iphone": {Organization: "partner", Person: "erin"},
	"grace-mac": {Organization: "acme", Person: "grace"},
}

func find(name string) (policy.Party, bool) {
	party, found := parties[name]
	return party, found
}

var _ = Describe("a VaultPolicy", func() {
	var document string
	BeforeEach(func() {
		data, err := os.ReadFile("../../../examples/vault/partner-deploy.yaml")
		Expect(err).NotTo(HaveOccurred())
		document = string(data)
	})
	check := func(changes ...string) error {
		GinkgoHelper()
		for i := 0; i < len(changes); i += 2 {
			Expect(document).To(ContainSubstring(changes[i]))
			document = strings.Replace(document, changes[i], changes[i+1], 1)
		}
		decoded, err := policy.Decode([]byte(document))
		if err != nil {
			return err
		}
		if err := decoded.Validate(); err != nil {
			return err
		}
		return decoded.ValidateParties(find)
	}

	It("refuses a device without Apple's evidence only if it says so", func() {
		alice := parties["alice-mac"]
		DeferCleanup(func() { parties["alice-mac"] = alice })
		unproven := alice
		unproven.Unattested = true
		parties["alice-mac"] = unproven
		Expect(check()).To(Succeed())
		Expect(check("  acceptSingleProvider: true\n", "  acceptSingleProvider: true\n  requireAttestedDevices: true\n")).To(MatchError(ContainSubstring("alice-mac has no proof from Apple")))
		parties["alice-mac"] = alice
		Expect(check()).To(Succeed())
	})

	It("accepts the examples", func() {
		Expect(check()).To(Succeed())
		data, err := os.ReadFile("../../../examples/vault/partner-release.yaml")
		Expect(err).NotTo(HaveOccurred())
		document = string(data)
		Expect(check()).To(Succeed())
	})

	It("takes threshold for tokens alone, and keeps the digests of policies without it", func() {
		plain, err := policy.Decode([]byte(document))
		Expect(err).NotTo(HaveOccurred())
		text, err := json.Marshal(plain.Spec)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(text)).NotTo(ContainSubstring("threshold"))

		data, err := os.ReadFile("../../../examples/vault/github-app-threshold.yaml")
		Expect(err).NotTo(HaveOccurred())
		document = string(data)
		Expect(check()).To(Succeed())
		Expect(check("  operations:\n", "  operations:\n    - {name: split, kind: reshare}\n")).To(MatchError(ContainSubstring("nobody has the secret to split it again")))
		document = string(data)
		Expect(check("  operations:\n", "  operations:\n    - {name: pay, kind: call, http: {url: 'https://a.example', header: X}, policy: 'permit (principal, action, resource);'}\n")).To(MatchError(ContainSubstring("threshold is only for the kind issue, and not for call")))
		document = string(data)
		Expect(check("  threshold: true\n", "    - {name: others, need: 2, members: [dan-mac, erin-mac]}\n  threshold: true\n")).To(MatchError(ContainSubstring("with threshold there is one group, and not 2")))
		document = string(data)
		Expect(check("need: 2, members: [alice", "need: 1, members: [alice")).To(MatchError(ContainSubstring("each holder has the whole key")))
	})

	DescribeTable("refuses", func(message string, changes ...string) {
		Expect(check(changes...)).To(MatchError(ContainSubstring(message)))
	},
		Entry("an unknown field", "unknown field", "  revision: 1", "  revision: 1\n  reveal: true"),
		Entry("a kind that would reveal the secret", `there is no kind "reveal"`, "kind: issue", "kind: reveal"),
		Entry("a key that both signs and makes tokens", "has both sign and issue", "  operations:\n", "  operations:\n    - {name: sign-release, kind: sign, policy: 'permit (principal, action, resource);'}\n"),
		Entry("a key that signs lists and makes tokens", "has both sign and issue", "  operations:\n", "  operations:\n    - {name: sign-files, kind: sign-batch, policy: 'permit (principal, action, resource);'}\n"),
		Entry("one person in every group", "bob could satisfy every group alone", "name: acme-people, need: 1, members: [alice-iphone, alice-mac, bob-iphone]", "name: acme-people, need: 1, members: [bob-iphone]",
			"name: partner-people, need: 1, members: [carol-iphone, dan-mac]", "name: partner-people, need: 1, members: [bob-mac]", "[acme-aws-1, acme-aws-2, partner-aws]}\n", "[acme-aws-1, bob-tablet, partner-aws, bob-watch]}\n"),
		Entry("more agreement than there are people", "needs 3, and its devices are of 2 people", "name: acme-people, need: 1", "name: acme-people, need: 3"),
		Entry("one provider beside devices, unless accepted", "every vault is with one provider", "acceptSingleProvider: true", "acceptSingleProvider: false", "[acme-aws-1, acme-aws-2, partner-aws]", "[acme-aws-1, partner-aws, erin-iphone]"),
		Entry("too few members", "group clouds needs 4 of 3 members", "name: clouds, need: 2", "name: clouds, need: 4"),
		Entry("a member in two groups", "one share cannot count twice", "carol-iphone, dan-mac", "carol-iphone, alice-mac"),
		Entry("a member that is not enrolled", "mallory is not enrolled", "carol-iphone", "mallory"),
		Entry("one organization that could act alone", "organization acme could satisfy every group alone", "[carol-iphone, dan-mac]", "[carol-iphone, bob-iphone]", "alice-mac, bob-iphone", "alice-mac"),
		Entry("one provider, unless accepted", "provider aws could satisfy every group of vaults alone", "acceptSingleProvider: true", "acceptSingleProvider: false"),
		Entry("one person with two devices", "alice could satisfy group acme-people alone", "name: acme-people, need: 1", "name: acme-people, need: 2"),
		Entry("a device as executor", "only a cloud vault can be an executor", "members: [acme-aws-1, partner-aws]}", "members: [alice-mac]}"),
		Entry("an organization that vouches for itself", "could vouch for itself", "independent: 1", "independent: 0"),
		Entry("a ledger whose witnesses could sign two versions", "needs 1 for the ledger of partner, and has 2 that count for it", "witnesses: {need: 1, members: [acme-aws-1", "witnesses: {need: 1, members: [acme-aws-2, acme-aws-1"),
		Entry("a ledger that would need its own organization's vault", "needs 2 for the ledger of acme, and has 1 that count for it", "witnesses: {need: 1, members: [acme-aws-1", "witnesses: {need: 2, members: [acme-aws-2, acme-aws-1"),
		Entry("a ledger without a witness of others", "needs 1 for the ledger of partner, and has 0 that count for it", "witnesses: {need: 1, members: [acme-aws-1, partner-aws]", "witnesses: {need: 1, members: [partner-aws]"),
		Entry("no number of witnesses", "leave it out to need none", "witnesses: {need: 1", "witnesses: {need: 0"),
		Entry("a witness twice", `has "partner-aws" twice`, "witnesses: {need: 1, members: [acme-aws-1", "witnesses: {need: 1, members: [partner-aws"),
		Entry("a device as witness", "only a cloud vault can be a witness", "witnesses: {need: 1, members: [acme-aws-1", "witnesses: {need: 1, members: [alice-mac"),
		Entry("no measurements of what runs", "says nothing of what runs", `"4": `, `"9": `),
		Entry("the measurements of a debug build", "all zeros", "\"4\": \""+strings.Repeat("a4", 48), "\"4\": \""+strings.Repeat("00", 48)),
		Entry("boot code without its command line", "PCR 4 needs PCR 12", `"12": `, `"11": `),
		Entry("trust that does not say who the vault is", "needs the check identity", "[identity, ", "["),
		Entry("an unknown check", `there is no check "vibes"`, "canaries]", "vibes]"),
		Entry("an operation that nobody could ask for", "no rule permits anything", "permit (principal, action, resource) when", "forbid (principal, action, resource) when"),
		Entry("a rule for another operation", "never happens here", "permit (principal, action, resource) when", `permit (principal, action == Action::"vault:other", resource) when`),
		Entry("a plain http API", "is not an https URL", "https://api.github.com", "http://api.github.com"),
	)

	It("accepts one organization on its own", func() {
		Expect(check("[acme, partner]", "[acme]", "[carol-iphone, dan-mac]", "[bob-iphone]", "alice-mac, bob-iphone", "alice-mac",
			"[acme-aws-1, acme-aws-2, partner-aws]", "[acme-aws-1, acme-aws-2]", "[acme-aws-1, partner-aws]", "[acme-aws-1]", "independent: 1", "independent: 0", "need: 1, members: [acme-aws-1, partner-aws]}", "need: 2, members: [acme-aws-1, acme-aws-2]}")).To(Succeed())
	})

	It("needs no witnesses", func() {
		Expect(check("  witnesses: {need: 1, members: [acme-aws-1, partner-aws]}\n", "")).To(Succeed())
	})

	It("needs no acceptance with a second provider", func() {
		Expect(check("acceptSingleProvider: true", "acceptSingleProvider: false", "[acme-aws-1, acme-aws-2, partner-aws]", "[acme-aws-1, partner-gcp]")).To(Succeed())
	})

	It("decides on a request by its input and who asks", func() {
		decoded, err := policy.Decode([]byte(document))
		Expect(err).NotTo(HaveOccurred())
		operation := decoded.FindOperation("github-token")
		job := &identity.Caller{Provider: "acme", Subject: "deploy-job", Claims: jwt.MapClaims{}}
		Expect(operation.Authorize(job, "github-app-key", map[string]any{"repository": "deploy"})).To(Equal([]string{"deploy-repo-only"}))
		_, err = operation.Authorize(job, "github-app-key", map[string]any{"repository": "payroll"})
		Expect(err).To(MatchError(ContainSubstring("no rule of operation github-token permits it")))
		_, err = operation.Authorize(job, "github-app-key", nil)
		Expect(err).To(HaveOccurred())
	})

	It("has a digest that every change changes", func() {
		first, err := policy.Decode([]byte(document))
		Expect(err).NotTo(HaveOccurred())
		second, err := policy.Decode([]byte(strings.Replace(document, "need: 2, members", "need: 1, members", 1)))
		Expect(err).NotTo(HaveOccurred())
		a, err := first.Digest()
		Expect(err).NotTo(HaveOccurred())
		Expect(second.Digest()).NotTo(Equal(a))
	})
})
