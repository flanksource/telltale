package vault_test

import (
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// These are of the version before vaults could run in a pod. Another digest would
// be another policy or member to every ledger that has one already.
var _ = Describe("what was signed before", func() {
	It("keeps its digests", func() {
		p := must(policy.Decode(must(os.ReadFile("../../examples/vault/partner-deploy.yaml"))))
		Expect(p.Digest()).To(Equal("67f03bfe0c0ae054f30a148b1ea1353820e977c29d9b1ed59d8ba839b2e40c58"))

		arn := func(rest string) string { return "arn:aws:" + rest }
		member := vault.Member{Organization: "acme", Name: "acme-aws-1", Role: vault.RoleVault, SignKey: []byte(strings.Repeat("s", 65)), ShareKey: []byte(strings.Repeat("k", 65)), URL: "https://vault.example",
			AWS: &vault.AWS{Account: "111111111111", Region: "eu-west-1", Issuer: "https://issuer.example", Role: arn("iam::111111111111:role/vault"), ObserverRole: arn("iam::111111111111:role/observer"), Key: arn("kms:eu-west-1:111111111111:key/a"),
				Trail: arn("cloudtrail:eu-west-1:111111111111:trail/a"), Bucket: "logs", Canaries: []string{arn("secretsmanager:eu-west-1:111111111111:secret:a")}, Probe: arn("secretsmanager:eu-west-1:111111111111:secret:b")}}
		Expect(member.Digest()).To(Equal("bdbd5c2b92fbdff175bb3933d388f156af85d05e3da0f01ab5a8a0f9f036e6fb"))
	})
})
