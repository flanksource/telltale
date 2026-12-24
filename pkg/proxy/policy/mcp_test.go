package policy_test

import (
	"errors"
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
  policy: |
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
		Entry("not also by rules", "spec:", "spec:\n  principals: [{anyAuthenticated: true}]", "decided by spec.policy alone"),
		Entry("not by a definition's", "spec:", "spec:\n  definitionRef: egress", "decided by spec.policy alone"),
		Entry("not by nothing", "permit (principal, action, resource);", "", "spec.policy"),
		Entry("not under a name that is no address", "name: docs", "name: Docs_1", "metadata.name"),
		Entry("not by a transform that has nothing", "  policy: |", "  transform: {}\n  policy: |", "spec.transform has neither"),
		Entry("nor by Cedar without a server", `  mcp: {url: "https://docs.example.com/mcp", credential: docs}`, "", "needs spec.mcp"),
	)

	It("has each transform checked with the variables it gets", func() {
		p, err := policy.Decode([]byte(strings.Replace(open, "  policy: |", "  transform: {tools: a, response: b}\n  policy: |", 1)))
		Expect(err).NotTo(HaveOccurred())
		Expect(p.Validate()).To(Succeed())
		checked := map[string][]string{}
		Expect(p.CheckTransform(func(expression string, variables []string) error {
			checked[expression] = variables
			return errors.New("it does not compile")
		})).To(MatchError("transform.tools: it does not compile\ntransform.response: it does not compile"))
		Expect(checked).To(Equal(map[string][]string{"a": {"tools", "caller", "server"}, "b": {"result", "method", "params", "caller", "server"}}))
		Expect((*policy.HTTPTransform)(nil).Check(nil)).To(Succeed())
	})
})

var _ = Describe("a policy with rules", func() {
	const rules = `apiVersion: telltale.flanksource.com/v1alpha1
kind: EgressPolicy
metadata: {name: coders}
spec:
  principals: [{anyAuthenticated: true}]
  rules: [{endpoints: [github], actions: ["*:read"]}]
  transform: `

	DescribeTable("can change requests and responses", func(transform, expected string) {
		p, err := policy.Decode([]byte(rules + transform))
		Expect(err).NotTo(HaveOccurred())
		if expected != "" {
			Expect(p.Validate()).To(MatchError(ContainSubstring(expected)))
			return
		}
		Expect(p.Validate()).To(Succeed())
		var checked [][]string
		Expect(p.CheckTransform(func(_ string, variables []string) error {
			checked = append(checked, variables)
			return nil
		})).To(Succeed())
		Expect(checked).To(Equal([][]string{{"request", "caller", "endpoint"}, {"response", "request", "caller", "endpoint"}}))
	},
		Entry("both", "{request: request, response: response}", ""),
		Entry("but not tools", "{tools: tools}", "spec.transform.tools is for an MCP server"),
		Entry("but not nothing", "{}", "spec.transform has neither request nor response"),
	)
})
