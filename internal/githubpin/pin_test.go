package githubpin_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/internal/githubpin"
)

func TestGitHubPin(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "GitHub names")
}

var ids = map[string]string{"acme": "1", "acme/app": "10", "acme/web": "11"}

func lookup(_ context.Context, name string) (string, error) {
	if id, ok := ids[name]; ok {
		return id, nil
	}
	return "", fmt.Errorf("no %s", name)
}

var _ = Describe("Pin", func() {
	DescribeTable("adds the ID of a name, and leaves the rest", func(file, before, after string) {
		out, changes, err := githubpin.Pin(context.Background(), lookup, file, []byte(before))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(out)).To(Equal(after))
		Expect(changes).To(HaveLen(1))
		again, changes, err := githubpin.Pin(context.Background(), lookup, file, out)
		Expect(err).NotTo(HaveOccurred())
		Expect(changes).To(BeEmpty())
		Expect(string(again)).To(Equal(after))
	},
		Entry("of an issuer", "broker.yaml",
			"# é\nkind: AccessBroker\nspec:\n  issuers:\n    - name: github\n      require:\n        repository_owner: acme # us\n  x: 1\n",
			"# é\nkind: AccessBroker\nspec:\n  issuers:\n    - name: github\n      require:\n        repository_owner: acme # us\n        repository_owner_id: \"1\"\n  x: 1\n"),
		Entry("of a principal, in a later document", "a.yaml",
			"a: 1\n---\nspec:\n  principals:\n    - claims: {ref: main, repository: 'acme/app'}\n",
			"a: 1\n---\nspec:\n  principals:\n    - claims: {ref: main, repository: 'acme/app', repository_id: \"10\"}\n"),
		Entry("of all of an owner's repositories", "a.yaml",
			"principals:\n  - claims:\n      repository: acme/*",
			"principals:\n  - claims:\n      repository: acme/*\n      repository_owner_id: \"1\""),
		Entry("in place of a word", "a.yaml",
			"principals:\n  - claims:\n      repository: acme/app\n      repository_id: REPLACE\n",
			"principals:\n  - claims:\n      repository: acme/app\n      repository_id: \"10\"\n"),
		Entry("of a subject", "a.yaml",
			"principals:\n  - provider: github\n    subject: repo:acme/app:ref:refs/heads/main\nroles: []\n",
			"principals:\n  - provider: github\n    subject: repo:acme/app:ref:refs/heads/main\n    claims: {repository_id: \"10\"}\nroles: []\n"),
		Entry("of a subject with other claims", "a.yaml",
			"principals: [{subject: \"repo:acme/app:environment:x\", claims: {ref: main}}]\n",
			"principals: [{subject: \"repo:acme/app:environment:x\", claims: {ref: main, repository_id: \"10\"}}]\n"),
		Entry("in JSON", "a.json",
			`[{"name":"github","require":{"repository_owner":"acme"}}]`,
			`[{"name":"github","require":{"repository_owner":"acme", "repository_owner_id": "1"}}]`),
		Entry("in the settings of a Worker", "wrangler.toml",
			"name = 'x'\nISSUERS = '''\n[{\"require\": {\"repository_owner\": \"acme\"}}]\n'''\n",
			"name = 'x'\nISSUERS = '''\n[{\"require\": {\"repository_owner\": \"acme\", \"repository_owner_id\": \"1\"}}]\n'''\n"),
		Entry("in Cedar", "policy.cedar",
			"// when context.repository == \"other/x\"\n@id(\"a\")\npermit (principal, action, resource)\nwhen {\n  context.repository == \"acme/app\" &&\n  context.ref == \"x\"\n};\n",
			"// when context.repository == \"other/x\"\n@id(\"a\")\npermit (principal, action, resource)\nwhen {\n  context.repository == \"acme/app\" && context.repository_id == \"10\" &&\n  context.ref == \"x\"\n};\n"),
		Entry("in Cedar that has the ID of its owner", "policy.cedar",
			"forbid (principal, action, resource) unless { context.repository_id == \"10\" && context.repository == \"acme/app\" && context.repository_owner_id == \"1\" };\npermit (principal, action, resource) when { context.repository_owner == \"acme\" };",
			"forbid (principal, action, resource) unless { context.repository_id == \"10\" && context.repository == \"acme/app\" && context.repository_owner_id == \"1\" };\npermit (principal, action, resource) when { context.repository_owner == \"acme\" && context.repository_owner_id == \"1\" };"),
		Entry("in Cedar with several names", "policy.cedar",
			`permit (principal, action, resource) when { context.repository == "acme/app" && context.repository_id == "10" || context.repository == "acme/web" };`,
			`permit (principal, action, resource) when { context.repository == "acme/app" && context.repository_id == "10" || context.repository == "acme/web" && context.repository_id == "11" };`),
		Entry("in the Cedar of a policy", "a.yaml",
			"spec:\n  policy: |\n    permit (principal, action, resource)\n    when { principal.getTag(\"repository\") == \"acme/app\" };\n  other: context.repository == \"acme/web\"\n",
			"spec:\n  policy: |\n    permit (principal, action, resource)\n    when { principal.getTag(\"repository\") == \"acme/app\" && principal.hasTag(\"repository_id\") && principal.getTag(\"repository_id\") == \"10\" };\n  other: context.repository == \"acme/web\"\n"),
	)

	It("says when a name has the ID of something else", func() {
		_, changes, err := githubpin.Pin(context.Background(), lookup, "a.yaml", []byte("x:\n  claims:\n    repository: acme/app\n    repository_id: \"9\"\n"))
		Expect(err).NotTo(HaveOccurred())
		Expect(changes).To(Equal([]githubpin.Change{{Line: 3, Name: "acme/app", Old: "9", New: "10"}}))
		Expect(changes[0].Conflicts()).To(BeTrue())
	})

	DescribeTable("leaves alone what has no name of GitHub's", func(file, text string) {
		out, changes, err := githubpin.Pin(context.Background(), func(context.Context, string) (string, error) { Fail("looked up"); return "", nil }, file, []byte(text))
		Expect(err).NotTo(HaveOccurred())
		Expect(changes).To(BeEmpty())
		Expect(string(out)).To(Equal(text))
	},
		Entry("a cluster", "a.yaml", "principals:\n  - subject: system:serviceaccount:dns:dns\n"),
		Entry("a repository of a request", "a.yaml", "policy: |\n  permit (principal, action, resource) when { context.repository == \"app\" };\n"),
		Entry("only IDs", "a.yaml", "principals:\n  - claims: {repository_id: \"10\"}\n"),
	)

	DescribeTable("refuses", func(file, text, problem string) {
		out, _, err := githubpin.Pin(context.Background(), lookup, file, []byte(text))
		Expect(err).To(MatchError(ContainSubstring(problem)))
		Expect(string(out)).To(Equal(text))
	},
		Entry("a name that is not there", "a.yaml", "claims: {repository: acme/gone}", "line 1: no acme/gone"),
		Entry("anybody's repository", "a.yaml", "\nclaims: {repository: \"*/app\"}", "line 2: \"*/app\" can be anybody's"),
		Entry("any owner", "a.yaml", "require: {repository_owner: \"a*\"}", "can be anybody"),
		Entry("a subject for anybody", "a.yaml", "principals: [{subject: \"repo:*/app:x\"}]", "can be anybody's"),
		Entry("a name that a rule forbids", "a.cedar", `forbid (principal, action, resource) when { context.repository == "acme/app" };`, "takes access away"),
		Entry("a name that is excepted", "a.cedar", `permit (principal, action, resource) when { !(context.repository == "acme/app") };`, "takes access away"),
		Entry("a value over several lines", "a.yaml", "claims:\n  repository: >-\n    acme/app\n", "by hand"),
	)
})

var _ = Describe("GitHub", func() {
	It("finds IDs, and holds names to how GitHub writes them", func(ctx SpecContext) {
		api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			Expect(r.Header.Get("Authorization")).To(Equal("Bearer t"))
			switch r.URL.Path {
			case "/users/acme":
				_, _ = fmt.Fprint(w, `{"id":1,"login":"acme"}`)
			case "/repos/acme/app", "/repositories/10", "/repos/Acme/app":
				_, _ = fmt.Fprint(w, `{"id":10,"full_name":"acme/app"}`)
			case "/repos/acme/old":
				http.Redirect(w, r, "/repositories/10", http.StatusMovedPermanently)
			case "/repos/acme/limited":
				w.WriteHeader(http.StatusForbidden)
			default:
				http.NotFound(w, r)
			}
		}))
		DeferCleanup(api.Close)
		github := githubpin.GitHub{API: api.URL, Token: "t"}
		Expect(github.ID(ctx, "acme")).To(Equal("1"))
		Expect(github.ID(ctx, "acme/app")).To(Equal("10"))
		for name, problem := range map[string]string{"acme/old": "acme/old is acme/app on GitHub", "Acme/app": "Acme/app is acme/app on GitHub", "acme/gone": "your login cannot see it", "acme/limited": "403"} {
			_, err := github.ID(ctx, name)
			Expect(err).To(MatchError(ContainSubstring(problem)), name)
		}
	})
})
