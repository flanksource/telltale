package access_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func TestAccess(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access policies")
}

func engineers() string {
	GinkgoHelper()
	document, err := os.ReadFile("testdata/engineers.yaml")
	Expect(err).NotTo(HaveOccurred())
	return string(document)
}

func decode(document string) *access.AccessPolicy {
	GinkgoHelper()
	policy, err := access.Decode([]byte(document))
	Expect(err).NotTo(HaveOccurred())
	return policy
}

// one is a policy with one role, and what more is given of its spec.
func one(role, spec string) string {
	return "apiVersion: telltale.flanksource.com/v1alpha1\nkind: AccessPolicy\nmetadata: {name: test}\nspec:\n" +
		"  principals: [{provider: google}]\n  roles: [{name: r, " + role + "}]\n" + spec
}

// sample has, for each type of target, one that holds up, and the access that
// it can have. Without any, it raises the person's own account.
var sample = map[string]struct {
	target   string
	possible []credential.Access
}{
	"github.app":         {`github: {app: {credential: a, repositories: [b], permissions: {contents: read}}}`, all},
	"github.team":        {`github: {team: {org: a, team: b}}`, nil},
	"github.orgRole":     {`github: {orgRole: {org: a, role: admin}}`, nil},
	"aws":                {`aws: {role: "arn:aws:iam::123456789012:role/a", region: eu-west-1}`, all},
	"gcp":                {`gcp: {project: example, roles: [roles/container.admin]}`, nil},
	"gcp.serviceAccount": {`gcp: {serviceAccount: {email: a@b.iam.gserviceaccount.com, scopes: ["https://a.example/b"]}}`, all},
	"kubernetes":         {`kubernetes: {cluster: a, clusterRole: view}`, []credential.Access{credential.LocalProxy, credential.Install, credential.InstallAuto}},
	"anthropic":          {`anthropic: {credential: a, models: [b]}`, remote},
	"openai":             {`openai: {credential: a, models: [b]}`, remote},
	"cloudflare":         {`cloudflare: {credential: a, account: "0123456789abcdef0123456789abcdef", permissions: ["d1:write"]}`, remote},
	"mcp":                {`mcp: {url: "https://a.example/mcp", tools: [b]}`, remote},
	"oidc":               {`oidc: {audience: "api://a"}`, []credential.Access{credential.Install}},
	"http":               {`http: {credential: a, url: "https://a.example", methods: [GET], paths: [/b]}`, remote},
}

var (
	all       = []credential.Access{credential.RemoteProxy, credential.LocalProxy, credential.Install, credential.InstallAuto}
	remote    = []credential.Access{credential.RemoteProxy}
	approvals = []access.Approval{access.Auto, access.Self, access.SelfTwoFactor, access.TwoMan}
)

// settle writes what goes with an approval, so that only the access and the
// target decide.
func settle(approval access.Approval) string {
	settled := fmt.Sprintf("approval: %s, maxDuration: 1h", approval)
	if approval == access.TwoMan {
		settled += ", approvers: [{provider: google}]"
	}
	return settled
}

var _ = Describe("an access policy", func() {
	It("can open every type of target, with rules and transforms for all of them", func() {
		policy := decode(engineers())
		Expect(policy.Validate()).To(Succeed())
		Expect(policy.CheckTransforms(transform.Check)).To(Succeed())
	})

	It("is the same once written out", func() {
		policy := decode(engineers())
		written, err := yaml.Marshal(policy)
		Expect(err).NotTo(HaveOccurred())
		Expect(decode(string(written))).To(Equal(policy))
	})

	It("is read from each visible .yaml file of a directory", func() {
		dir := GinkgoT().TempDir()
		for name, document := range map[string]string{
			"github.yaml": strings.Replace(one("", ""), "name: test", "name: github", 1), "aws.yaml": strings.Replace(one("", ""), "name: test", "name: aws", 1),
			".draft.yaml": "not a policy", "notes.md": "not a policy",
		} {
			Expect(os.WriteFile(filepath.Join(dir, name), []byte(document), 0o600)).To(Succeed())
		}
		loaded, err := access.LoadPath(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded).To(HaveExactElements(HaveField("Name", "aws"), HaveField("Name", "github")))
	})

	It("tells apart policies and roles by name alone, whatever file they are in", func() {
		named := func(policy string, roles ...string) access.AccessPolicy {
			named := access.AccessPolicy{}
			named.Name = policy
			for _, role := range roles {
				named.Spec.Roles = append(named.Spec.Roles, access.Role{Name: role})
			}
			return named
		}
		Expect(access.CheckNames([]access.AccessPolicy{named("a", "read", "admin"), named("b", "logs")})).To(Succeed())
		Expect(access.CheckNames([]access.AccessPolicy{named("a", "admin"), named("b", "logs"), named("c", "admin")})).To(MatchError(`role "admin" is in the policies a and c: a credential says only the name of its role`))
		Expect(access.CheckNames([]access.AccessPolicy{named("a", "read"), named("a", "logs")})).To(MatchError(`two policies are named "a"`))
	})

	DescribeTable("takes no AWS role that no session could be made of", func(field, value, why string) {
		aws := map[string]string{"region": "eu-west-1", "sessionPolicy": `{"Statement":{"Effect":"Allow","NotAction":["iam:*"],"Resource":"*"}}`}
		role := func() *access.AccessPolicy {
			return decode(one(fmt.Sprintf(`aws: {role: "arn:aws:iam::123456789012:role/a", region: %q, sessionPolicy: %q}, approval: self, maxDuration: 1h, access: [install]`, aws["region"], aws["sessionPolicy"]), ""))
		}
		Expect(role().Validate()).To(Succeed())
		aws[field] = value
		Expect(role().Validate()).To(MatchError(ContainSubstring(why)))
	},
		Entry("a region that is another host", "region", "evil.example.com/x", `region "evil.example.com/x" is not one of AWS`),
		Entry("a zone", "region", "eu-west-1a", "is not one of AWS"),
		Entry("a policy that is not JSON", "sessionPolicy", `{`, "sessionPolicy is not JSON"),
		Entry("a list", "sessionPolicy", `[]`, "sessionPolicy must be an object"),
		Entry("null", "sessionPolicy", `null`, "sessionPolicy must be an object"),
		Entry("no statement", "sessionPolicy", `{"Version":"2012-10-17"}`, "sessionPolicy has no Statement"),
		Entry("an empty list of them", "sessionPolicy", `{"Statement":[]}`, "sessionPolicy has no Statement"),
		Entry("a statement that is text", "sessionPolicy", `{"Statement":["Allow"]}`, "Statement[0] must be an object"),
		Entry("no effect", "sessionPolicy", `{"Statement":{"Action":"*","Resource":"*"}}`, "Effect must be Allow or Deny"),
		Entry("no action", "sessionPolicy", `{"Statement":[{"Effect":"Allow","Resource":"*"}]}`, "needs either Action or NotAction"),
		Entry("no resource", "sessionPolicy", `{"Statement":[{"Effect":"Allow","Action":"*"}]}`, "needs either Resource or NotResource"),
		Entry("a principal, which only the policy of a resource has", "sessionPolicy", `{"Statement":[{"Effect":"Allow","Principal":"*","Action":"*","Resource":"*"}]}`, "Principal"),
	)

	It("combines each target with each approval and access that it can have, and no other", func() {
		for name, target := range sample {
			for _, approval := range approvals {
				for _, way := range append([]credential.Access{""}, all...) {
					role := target.target + ", privileged: true, " + settle(approval)
					if way != "" {
						role += ", access: [" + string(way) + "]"
					}
					enough := approval == access.SelfTwoFactor || approval == access.TwoMan
					reaches := way == "" && len(target.possible) == 0
					for _, possible := range target.possible {
						reaches = reaches || possible == way
					}
					err := decode(one(role, "")).Validate()
					Expect(err == nil).To(Equal(enough && reaches), "%s, %s, %q: %v", name, approval, way, err)
				}
			}
		}
	})

	It("gives away no credential that lasts longer than any grant of its role", func() {
		role := func(duration, way string) string {
			return sample["github.app"].target + ", approval: self, maxDuration: " + duration + ", access: [" + way + "]"
		}
		Expect(decode(one(role("59m", "remote-proxy, install"), "")).Validate()).To(MatchError(ContainSubstring("maxDuration must be at least 1h0m0s")))
		Expect(decode(one(role("59m", "remote-proxy"), "")).Validate()).To(Succeed(), "a gateway keeps it")
		Expect(decode(one(role("1h", "install"), "")).Validate()).To(Succeed())
	})

	DescribeTable("can be for workloads, which have nobody to ask and no laptop", func(role, expected string) {
		err := decode(one(role, "  callers: workloads\n")).Validate()
		if expected == "" {
			Expect(err).NotTo(HaveOccurred())
			return
		}
		Expect(err).To(MatchError(ContainSubstring(expected)))
	},
		Entry("installed", sample["github.app"].target+", approval: auto, access: [install]", ""),
		Entry("privileged", sample["aws"].target+", privileged: true, approval: auto, access: [remote-proxy]", ""),
		Entry("not with an approval", sample["aws"].target+", access: [install], "+settle(access.Self), "a workload can only have auto"),
		Entry("not through a laptop", sample["aws"].target+", approval: auto, access: [local-proxy]", "needs a laptop's agent"),
		Entry("not as themselves", sample["github.team"].target+", approval: auto", "a workload does not have"),
	)

	DescribeTable("does not hold up", func(from, to, expected string) {
		document := engineers()
		Expect(document).To(ContainSubstring(from))
		Expect(decode(strings.Replace(document, from, to, 1)).Validate()).To(MatchError(ContainSubstring(expected)))
	},
		Entry("without a name", "metadata: {name: engineers}", "metadata: {}", "metadata.name is required"),
		Entry("for nobody", "    - {provider: google, claims: {groups: engineering@example.com}}\n", "", "spec.principals is required"),
		Entry("for anybody", "{provider: google, claims: {groups: engineering@example.com}}", "{}", "at least one selector"),
		Entry("with two roles of a name", "name: gpt", "name: claude", `"claude" is used twice`),
		Entry("with a name that is no name", "name: gpt", "name: GPT 5", "lowercase letters"),
		Entry("with a role on nothing", "      openai: {credential: openai, models: [\"*\"]}\n", "", "it opens nothing"),
		Entry("with a role on two targets", "      openai: {", "      anthropic: {credential: a, models: [b]}\n      openai: {", "it opens anthropic and openai"),
		Entry("with two ways into GitHub", "        team: {org: example", "        orgRole: {org: example, role: admin}\n        team: {org: example", "exactly one of app, team or orgRole"),
		Entry("with all repositories by leaving them out", "repositories: [storefront], ", "", "app.repositories is required"),
		Entry("with a repository's owner", "[storefront]", "[example/storefront]", "without its owner"),
		Entry("with an unknown level", "contents: write", "contents: all", "app.permissions.contents"),
		Entry("with a role Google cannot end", "roles/container.admin", "roles/editor", "cannot limit roles/editor in time"),
		Entry("with a role that can keep itself", "roles/container.admin", "roles/resourcemanager.projectIamAdmin", "could keep it"),
		Entry("with a project and a folder", "{project: example-prod,", "{folder: \"1\", project: example-prod,", "exactly one of project, folder or organization"),
		Entry("with an AWS account's user", ":role/staging-admin", ":user/ada", "not the ARN of an IAM role"),
		Entry("with an MCP server that is the API server of a cluster", "https://docs.example.com/mcp", "https://kubernetes.default.svc.cluster.local/mcp", "API server"),
		Entry("with an address in a cluster", "https://billing.example.com", "https://billing.internal", "public internet"),
		Entry("with an approval that is none", "approval: two-man", "approval: maybe", `"maybe" is not one of auto, self, self-2fa, two-man`),
		Entry("with nobody to approve", "      approvers: [{claims: {groups: platform-owners@example.com}}]\n", "", "approvers is required"),
		Entry("with approvers who have no say", "approval: self\n", "approval: self\n      approvers: [{provider: google}]\n", "approvers has no effect"),
		Entry("with power that is not marked", "      privileged: true\n", "", "cluster-admin can do everything"),
		Entry("with an emergency that waits", "approval: self-2fa\n      emergency: true", "approval: two-man\n      emergency: true", "emergency goes with approval self-2fa"),
		Entry("with an emergency that lasts", "maxDuration: 1h\n      unenforced: true\n\n", "maxDuration: 2h\n      unenforced: true\n\n", "between 1m and 1h"),
		Entry("without an end", "      maxDuration: 8h\n", "", "maxDuration is required"),
		Entry("with an end after the sign-in's", "maxDuration: 8h", "maxDuration: 13h", "between 1m and 12h"),
		Entry("with a mistyped action", "access:request", "acces:request", `there is no action "acces:request"`),
		Entry("with a mistyped target", "github:pulls/merge", "git:pulls/merge", "there is no action"),
		Entry("with an action of another target", "github:pulls/merge", "aws:s3:GetObject", "never happens in a role on github"),
		Entry("with Cedar that cannot be read", "forbid (principal, action == Action::\"access:request\"", "forbid (principal", "spec.policy"),
		Entry("with a transform of nothing", "    grant: grant\n    response: response\n", "    {}\n", "spec.transform has no expression"),
		Entry("with tools of something else", "      approval: self\n      access: [remote-proxy, local-proxy]", "      transform: {tools: tools}\n      approval: self\n      access: [remote-proxy, local-proxy]", "transform.tools is for an MCP server"),
	)

	It("refuses fields it does not know", func() {
		_, err := access.Decode([]byte(strings.Replace(engineers(), "privileged:", "priviliged:", 1)))
		Expect(err).To(MatchError(ContainSubstring("priviliged")))
		_, err = access.Decode([]byte(strings.Replace(engineers(), "      approval: auto\n", "      approval: auto\n      approval: self\n", 1)))
		Expect(err).To(MatchError(ContainSubstring("approval")))
		_, err = access.Decode([]byte(strings.Replace(engineers(), "kind: AccessPolicy", "kind: EgressPolicy", 1)))
		Expect(err).To(MatchError(ContainSubstring("want apiVersion")))
	})
})

var _ = Describe("rules on requests", func() {
	const (
		ofRequests = "    @id(\"a\")\n    forbid (principal, action in Action::\"delete\", resource);\n"
		ofGrants   = "    @id(\"a\")\n    forbid (principal, action == Action::\"access:request\", resource);\n"
		ofBoth     = "    @id(\"a\")\n    forbid (principal, action, resource);\n"
	)
	// given has a role reached one way, with these rules for all roles.
	given := func(name string, way credential.Access, more, spec string) error {
		role := sample[name].target + ", privileged: true, " + settle(access.TwoMan) + more
		if way != "" {
			role += ", access: [" + string(way) + "]"
		}
		return decode(one(role, spec)).Validate()
	}

	It("apply to every target alike, and are refused wherever telltale would not see the requests", func() {
		for name, target := range sample {
			ways := target.possible
			if len(ways) == 0 {
				ways = []credential.Access{""}
			}
			for _, way := range ways {
				for _, rules := range []string{"  policy: |\n" + ofRequests, "  policy: |\n" + ofBoth, "  transform: {request: request}\n", "  transform: {response: response}\n"} {
					about := fmt.Sprintf("%s by %q with %s", name, way, rules)
					if way.Proxied() {
						Expect(given(name, way, "", rules)).To(Succeed(), about)
						Expect(given(name, way, ", unenforced: true", rules)).To(MatchError(ContainSubstring("unenforced has no effect")), about)
						continue
					}
					Expect(given(name, way, "", rules)).To(MatchError(ContainSubstring("cannot reach its requests")), about)
					Expect(given(name, way, ", unenforced: true", rules)).To(Succeed(), about)
				}
				for _, rules := range []string{"  policy: |\n" + ofGrants, "  transform: {grant: grant}\n"} {
					Expect(given(name, way, "", rules)).To(Succeed(), "%s by %q with %s", name, way, rules)
				}
			}
		}
	})

	DescribeTable("of the role itself cannot be accepted as unenforced", func(own, expected string) {
		role := sample["aws"].target + ", " + settle(access.Self) + ", access: [local-proxy, install], " + own
		Expect(decode(one(role, "")).Validate()).To(MatchError(ContainSubstring(expected)))
	},
		Entry("in Cedar", `policy: '@id("own") forbid (principal, action == Action::"aws:s3:DeleteObject", resource);'`, `@id "own" decides on requests, but access install gives the credential away`),
		Entry("in CEL", `transform: {response: response}`, "transform changes requests, but access install gives the credential away"),
	)

	It("have every expression checked, with the variables it gets", func() {
		policy := decode(strings.Replace(engineers(), "    grant: grant\n    response: response\n", "    grant: a\n    tools: b\n    response: c\n", 1))
		Expect(policy.Validate()).To(Succeed())
		checked := map[string][]string{}
		Expect(policy.CheckTransforms(func(expression string, variables []string) error {
			checked[expression] = variables
			return nil
		})).To(Succeed())
		Expect(checked).To(Equal(map[string][]string{
			"a": {"grant", "caller", "role"}, "b": {"tools", "caller", "server", "role"},
			"c": {"response", "request", "caller", "endpoint", "role"}, "params": {"method", "params", "caller", "server", "role"},
		}))
		broken := decode(strings.Replace(engineers(), "    grant: grant\n", "    grant: grant.\n", 1))
		Expect(broken.CheckTransforms(transform.Check)).To(MatchError(ContainSubstring("spec.transform.grant")))
	})
})
