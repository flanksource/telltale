package policy_test

import (
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/policy"
)

func TestPolicy(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Egress policies")
}

const open = `apiVersion: telltale.flanksource.com/v1alpha1
kind: EgressPolicy
metadata: {name: docs}
spec:
  mcp: {url: "https://docs.example.com/mcp", credential: docs}
  cedar: |
    @id("everyone")
    permit (principal, action, resource);
`

var _ = Describe("a policy with an MCP server", func() {
	check := func(document string) error {
		GinkgoHelper()
		p, err := policy.Decode([]byte(document))
		Expect(err).NotTo(HaveOccurred())
		return p.Validate()
	}

	It("holds up, but not for a definition", func() {
		Expect(check(open)).To(Succeed())
		p, err := policy.Decode([]byte(open))
		Expect(err).NotTo(HaveOccurred())
		Expect(p.ValidateAgainst(nil, nil)).To(MatchError(ContainSubstring("MCP gateway")))
	})

	DescribeTable("must be on the public internet", func(url string) {
		Expect(check(strings.Replace(open, "https://docs.example.com/mcp", url, 1))).To(MatchError(ContainSubstring("spec.mcp.url")))
	},
		Entry("not http", "http://docs.example.com/mcp"),
		Entry("no address", "docs.example.com"),
		Entry("a login in it", "https://a:b@docs.example.com/mcp"),
		Entry("an address of the host", "https://localhost/mcp"),
		Entry("a name of the host", "https://app.localhost/mcp"),
		Entry("a name in a cluster", "https://captain/mcp"),
		Entry("a service in a cluster", "https://captain.agents.svc.cluster.local/mcp"),
		Entry("a cloud's metadata", "https://metadata.google.internal/mcp"),
		Entry("an IPv4 address", "https://169.254.169.254/mcp"),
		Entry("a short IPv4 address", "https://127.1/mcp"),
		Entry("an IPv4 address in hexadecimal", "https://0x7f.0x1/mcp"),
		Entry("an IPv6 address", "https://[::1]/mcp"),
		Entry("a final dot", "https://metadata.google.internal./mcp"),
	)

	DescribeTable("is decided in one place", func(from, to, expected string) {
		Expect(check(strings.Replace(open, from, to, 1))).To(MatchError(ContainSubstring(expected)))
	},
		Entry("not also by rules", "spec:", "spec:\n  principals: [{anyAuthenticated: true}]", "decided by spec.cedar alone"),
		Entry("not by a definition's", "spec:", "spec:\n  definitionRef: egress", "decided by spec.cedar alone"),
		Entry("not by nothing", "permit (principal, action, resource);", "", "spec.cedar"),
		Entry("not under a name that is no address", "name: docs", "name: Docs_1", "metadata.name"),
		Entry("nor by Cedar without a server", `  mcp: {url: "https://docs.example.com/mcp", credential: docs}`, "", "needs spec.mcp"),
	)
})
