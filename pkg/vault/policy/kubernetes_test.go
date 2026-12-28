package policy_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/policy"
)

const inPod = `apiVersion: telltale.flanksource.com/v1alpha1
kind: VaultPolicy
metadata: {name: internal-deploy}
spec:
  revision: 1
  organizations: [acme]
  secrets: [api-key]
  groups:
    - {name: people, need: 1, members: [alice, bob]}
    - {name: vaults, need: 1, members: [pod]}
  acceptSingleProvider: true
  trust:
    - name: cluster
      platform: kubernetes
      checks: [identity, measurements]
      measurements:
        - release: v1.0.0
          image: "sha256:a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4a4"
      observers: {need: 1, independent: 0}
      maxAge: 10m
  vaults: cluster
  executors: {trust: cluster, members: [pod]}
  operations:
    - name: call
      kind: call
      http: {url: "https://api.example.com", header: X-Key}
      policy: '@id("all") permit (principal, action, resource);'
`

var _ = Describe("a VaultPolicy that trusts Kubernetes", func() {
	members := map[string]policy.Party{
		"alice": {Organization: "acme", Person: "alice"}, "bob": {Organization: "acme", Person: "bob"},
		"pod": {Organization: "acme", Provider: "kubernetes"}, "pod-2": {Organization: "acme", Provider: "kubernetes"}, "machine": {Organization: "acme", Provider: "aws"},
	}
	check := func(changes ...string) error {
		GinkgoHelper()
		document := inPod
		for i := 0; i < len(changes); i += 2 {
			Expect(document).To(ContainSubstring(changes[i]))
			document = strings.Replace(document, changes[i], changes[i+1], 1)
		}
		decoded, err := policy.Decode([]byte(document))
		Expect(err).NotTo(HaveOccurred())
		if err := decoded.Validate(); err != nil {
			return err
		}
		return decoded.ValidateParties(func(name string) (policy.Party, bool) {
			party, found := members[name]
			return party, found
		})
	}

	It("accepts the image of a pod", func() { Expect(check()).To(Succeed()) })

	pcrs := `pcrs: {"4": "` + strings.Repeat("a4", 48) + `", "12": "` + strings.Repeat("c2", 48) + `"}`
	image := `image: "sha256:` + strings.Repeat("a4", 32) + `"`
	DescribeTable("refuses", func(message string, changes ...string) {
		Expect(check(changes...)).To(MatchError(ContainSubstring(message)))
	},
		Entry("a platform that there is not", `there is no platform "docker"`, "platform: kubernetes", "platform: docker"),
		Entry("logs, which a cluster can't prove", "a cluster can't prove log-integrity", "[identity, measurements]", "[identity, measurements, log-integrity]"),
		Entry("a key policy, which a cluster can't prove", "a cluster can't prove key-policy", "[identity, measurements]", "[identity, measurements, key-policy]"),
		Entry("trust without the image", "needs the check measurements", "[identity, measurements]", "[identity]"),
		Entry("how long logs are kept", "minRetention", "maxAge: 10m", "maxAge: 10m\n      minRetention: 8760h"),
		Entry("the registers of a machine", "names an image and no PCRs", image, pcrs),
		Entry("an image and registers", "names an image and no PCRs", image, image+"\n          "+pcrs),
		Entry("a tag, which can become another image", "is not sha256:", image, "image: ghcr.io/acme/vault:v1"),
		Entry("an image as the measurement of a machine", "names PCRs and no image", "platform: kubernetes", "platform: aws-nitro"),
		Entry("the image of a pod where no platform is named", "names PCRs and no image", "      platform: kubernetes\n", ""),
		Entry("time for logs to settle", "settle", "      kind: call", "      kind: call\n      settle: 20m"),
		Entry("a machine under the trust of a cluster", "machine runs on aws, and trust cluster is for kubernetes", "members: [pod]}\n  operations", "members: [machine]}\n  operations"),
		Entry("a pod under the trust of a machine", "pod runs on kubernetes, and trust cluster is for aws-nitro", "platform: kubernetes", "platform: aws-nitro", image, pcrs),
		Entry("a pod that witnesses a ledger", "can't be a witness", "  vaults: cluster", "  witnesses: {need: 1, members: [pod]}\n  vaults: cluster"),
		Entry("one cluster, unless accepted", "set acceptSingleProvider to accept that", "acceptSingleProvider: true", "acceptSingleProvider: false"),
		Entry("clusters without a device", "could satisfy every group alone", "[alice, bob]", "[pod-2]"),
	)
})
