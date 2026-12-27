package policy_test

import (
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/policy"
)

var _ = Describe("a VaultPolicy whose keys a key service has", func() {
	read := func(changes ...string) *policy.VaultPolicy {
		GinkgoHelper()
		data, err := os.ReadFile("../../../examples/vault/github-app-in-kms.yaml")
		Expect(err).NotTo(HaveOccurred())
		document := string(data)
		for i := 0; i < len(changes); i += 2 {
			Expect(document).To(ContainSubstring(changes[i]))
			document = strings.Replace(document, changes[i], changes[i+1], 1)
		}
		decoded, err := policy.Decode([]byte(document))
		Expect(err).NotTo(HaveOccurred())
		return decoded
	}

	It("says where the key is, and is not for a vault", func() {
		p := read()
		Expect(p.Validate()).To(Succeed())
		address, found := p.KeyOf("build-runners")
		Expect(found).To(BeTrue())
		version, google := policy.GoogleKeyVersion(address)
		Expect(google).To(BeTrue())
		Expect(version).To(Equal("projects/acme-prod/locations/europe-west1/keyRings/telltale-access/cryptoKeys/build-runners/cryptoKeyVersions/1"))
		Expect(p.ValidateParties(find)).To(MatchError(ContainSubstring("spec.keys is for an access broker")))
	})

	DescribeTable("refuses", func(message string, changes ...string) {
		Expect(read(changes...).Validate()).To(MatchError(ContainSubstring(message)))
	},
		Entry("groups beside keys", "in place of groups", "  operations:\n", "  groups: [{name: people, need: 1, members: [alice-iphone]}]\n  operations:\n"),
		Entry("a key without its version", "is not a version of a Google Cloud KMS key", "/cryptoKeyVersions/1", ""),
		Entry("a secret without a key", `lacks "other"`, "secrets: [build-runners]", "secrets: [build-runners, other]"),
		Entry("a key of no secret", "not among spec.secrets", "- secret: build-runners", "- secret: other"),
		Entry("a key that signs anything", "exactly one operation, of the kind issue", "kind: issue", "kind: sign"),
		Entry("a time in a ledger", "needs a ledger", "kind: issue", "kind: issue\n      settle: 20m"),
		Entry("another GitHub", "github.api cannot be changed", `appId: "123456"`, "appId: \"123456\"\n        api: https://github.example.com"),
	)
})
