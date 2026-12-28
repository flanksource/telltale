package cedar_test

import (
	"encoding/json"
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

func TestCedar(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Cedar policies")
}

const (
	account  = "0123456789abcdef0123456789abcdef"
	database = "8dd73741-d5a8-491d-b9ab-7dd272b89cb8"
)

func job(changes map[string]string) *identity.Caller {
	claims := map[string]any{
		"repository_owner_id": "1", "repository_id": "10",
		"ref": "refs/heads/main", "environment": "production", "event_name": "workflow_dispatch",
		"workflow_ref": "acme/app/.github/workflows/deploy.yml@refs/heads/main",
	}
	for name, value := range changes {
		claims[name] = value
	}
	return &identity.Caller{Provider: "github", Subject: "repo:acme/app:environment:production", Claims: claims}
}

func upload(attachments ...string) cloudflare.Access {
	return cloudflare.Access{Operation: "worker:upload", Resource: cloudflare.Resource{Type: "Worker", ID: "app"}, Attachments: attachments}
}

var _ = Describe("Policies", func() {
	var policies *cedar.Policies

	BeforeEach(func() {
		document, err := os.ReadFile("testdata/policy.cedar")
		Expect(err).NotTo(HaveOccurred())
		policies, err = cedar.Load("policy.cedar", document)
		Expect(err).NotTo(HaveOccurred())
	})

	It("lets an app do everything Wrangler was recorded doing to deploy it", func() {
		recorded, err := os.ReadFile("testdata/wrangler.json")
		Expect(err).NotTo(HaveOccurred())
		var requests []cloudflare.Request
		Expect(json.Unmarshal(recorded, &requests)).To(Succeed())
		Expect(len(requests)).To(BeNumerically(">", 20))
		for _, request := range requests {
			access, err := cloudflare.Decode(account, request)
			Expect(err).NotTo(HaveOccurred(), request.Method+" "+request.Target)
			decision, err := policies.Authorize(job(nil), access)
			Expect(err).NotTo(HaveOccurred())
			Expect(decision.Allow).To(BeTrue(), request.Method+" "+request.Target)

			decision, err = policies.Authorize(job(map[string]string{"repository_id": "11"}), access)
			Expect(err).NotTo(HaveOccurred())
			Expect(decision.Allow).To(BeFalse(), "another repository: "+request.Method+" "+request.Target)
		}
	})

	DescribeTable("refuses",
		func(changes map[string]string, access cloudflare.Access) {
			decision, err := policies.Authorize(job(changes), access)
			Expect(err).NotTo(HaveOccurred())
			Expect(decision.Allow).To(BeFalse())
		},
		Entry("another organization", map[string]string{"repository_owner_id": "2"}, upload()),
		Entry("another branch", map[string]string{"ref": "refs/heads/feature"}, upload()),
		Entry("another workflow", map[string]string{"workflow_ref": "acme/app/.github/workflows/ci.yml@refs/heads/main"}, upload()),
		Entry("another environment", map[string]string{"environment": "preview"}, upload()),
		Entry("a pull request", map[string]string{"event_name": "pull_request_target"}, upload()),
		Entry("another app's database attached", nil, upload("d1:"+database, "d1:other")),
		Entry("another Worker", nil, cloudflare.Access{Operation: "worker:upload", Resource: cloudflare.Resource{Type: "Worker", ID: "other"}}),
		Entry("another database", nil, cloudflare.Access{Operation: "d1:query", Resource: cloudflare.Resource{Type: "D1Database", ID: "other"}}),
		Entry("another bucket", nil, cloudflare.Access{Operation: "r2:put", Resource: cloudflare.Resource{Type: "Bucket", ID: "other"}, Key: "releases/a"}),
		Entry("a folder beside the allowed one", nil, cloudflare.Access{Operation: "r2:put", Resource: cloudflare.Resource{Type: "Bucket", ID: "files"}, Key: "releases-old/a"}),
		Entry("another domain", nil, cloudflare.Access{Operation: "worker:set-domains", Resource: cloudflare.Resource{Type: "Worker", ID: "app"}, Hostnames: []string{"app.example.com", "www.example.com"}}),
		Entry("a claim posing as the object's key", map[string]string{"key": "releases/a"},
			cloudflare.Access{Operation: "r2:put", Resource: cloudflare.Resource{Type: "Bucket", ID: "files"}, Key: "private/a"}),
	)

	DescribeTable("lets the gateway be opened only by name", func(rule string, expected string) {
		loaded, err := cedar.Load("policy.cedar", []byte(`@id("a") `+rule))
		Expect(err).NotTo(HaveOccurred())
		if expected == "" {
			Expect(loaded.RequireActions()).To(Succeed())
			return
		}
		Expect(loaded.RequireActions()).To(MatchError(ContainSubstring(expected)))
	},
		Entry("not to everything", `permit (principal, action, resource);`, "permits every action"),
		Entry("not to every change", `permit (principal, action in [Action::"d1:read", Action::"write"], resource);`, "permits a group of every target's actions"),
		Entry("though every change can be forbidden", `forbid (principal, action in Action::"delete", resource);`, ""),
	)

	It("knows the job as a workload, and what deletes", func() {
		loaded, err := cedar.Load("policy.cedar", []byte(`@id("all") permit (principal is Workload, action, resource);
@id("no") forbid (principal == Workload::"github/repo:acme/app:environment:production", action in Action::"delete", resource);`))
		Expect(err).NotTo(HaveOccurred())
		for method, allow := range map[string]bool{"GET": true, "DELETE": false} {
			access, err := cloudflare.Decode(account, cloudflare.Request{Method: method, Target: "/client/v4/accounts/" + account + "/d1/database/" + database})
			Expect(err).NotTo(HaveOccurred())
			decision, err := loaded.Authorize(job(nil), access)
			Expect(err).NotTo(HaveOccurred())
			Expect(decision.Allow).To(Equal(allow), method)
		}
	})

	It("names the rule that allowed a request", func() {
		Expect(policies.Authorize(job(nil), upload())).To(Equal(cedar.Decision{Allow: true, Rules: []string{"app-deploys"}}))
	})

	It("refuses when a forbid rule cannot be evaluated", func() {
		caller := job(nil)
		delete(caller.Claims, "event_name")
		Expect(policies.Authorize(caller, upload())).To(Equal(cedar.Decision{Rules: []string{"no-pull-requests"}}))
	})

	Describe("with Cloudflare's permissions", func() {
		const document = `
@id("shop-database")
permit (principal, action in Action::"d1:write", resource in D1DatabaseName::"shop");
@id("shop-worker")
permit (principal, action in [Action::"worker:upload", Action::"workers:scripts:secrets:put"], resource == Worker::"shop")
when {
  ["d1:shop", "images"].containsAll(context.attachments_by_name) &&
  (action != Action::"workers:scripts:secrets:put" || (context.body.hasTag("name") && context.body.getTag("name") == "KEY"))
};
@id("reads")
permit (principal, action in Action::"d1:metadata:read", resource == Account::"` + account + `")
unless { context.query.hasTag("name") || context.path like "d1/insights/*" };`

		decide := func(method, target, body string, databases map[string]string) cedar.Decision {
			policies, err := cedar.Load("policy.cedar", []byte(document))
			Expect(err).NotTo(HaveOccurred())
			Expect(policies.ByName()).To(BeTrue())
			Expect(policies.RequireActions()).To(Succeed())
			request := cloudflare.Request{Method: method, Target: "/client/v4/accounts/" + account + target}
			if body != "" {
				Expect(json.Unmarshal([]byte(body), &request.Body)).To(Succeed())
			}
			access, err := cloudflare.Decode(account, request)
			Expect(err).NotTo(HaveOccurred())
			if access.Databases == nil {
				access.Databases = databases
			}
			decision, err := policies.Authorize(job(nil), access)
			Expect(err).NotTo(HaveOccurred())
			return decision
		}
		shop := map[string]string{database: "shop"}

		DescribeTable("allows",
			func(method, target, body, rule string) {
				Expect(decide(method, target, body, shop)).To(Equal(cedar.Decision{Allow: true, Rules: []string{rule}}))
			},
			Entry("creating the database", "POST", "/d1/database", `{"name":"shop"}`, "shop-database"),
			Entry("querying it, by the older name of that request", "POST", "/d1/database/"+database+"/query", `{"sql":"SELECT 1"}`, "shop-database"),
			Entry("attaching it", "POST", "/workers/scripts/shop/versions", `{"bindings":[{"name":"DB","type":"d1","id":"`+database+`"}]}`, "shop-worker"),
			Entry("setting the one secret", "PUT", "/workers/scripts/shop/secrets", `{"name":"KEY","text":"x","type":"secret_text"}`, "shop-worker"),
			Entry("listing databases", "GET", "/d1/database", "", "reads"),
		)

		DescribeTable("refuses",
			func(method, target, body string, databases map[string]string) {
				Expect(decide(method, target, body, databases).Allow).To(BeFalse())
			},
			Entry("creating another database", "POST", "/d1/database", `{"name":"billing"}`, shop),
			Entry("a database of another name", "POST", "/d1/database/"+database+"/query", `{"sql":"SELECT 1"}`, map[string]string{database: "billing"}),
			Entry("a database whose name is not known", "DELETE", "/d1/database/"+database, "", nil),
			Entry("attaching another", "POST", "/workers/scripts/shop/versions", `{"bindings":[{"name":"DB","type":"d1","id":"`+database+`"}]}`, map[string]string{database: "billing"}),
			Entry("attaching one whose ID is the allowed name", "POST", "/workers/scripts/shop/versions", `{"bindings":[{"name":"DB","type":"d1","id":"shop"}]}`, map[string]string{"shop": "billing"}),
			Entry("another secret", "PUT", "/workers/scripts/shop/secrets", `{"name":"OTHER","text":"x","type":"secret_text"}`, shop),
			Entry("an operation outside the permission", "PUT", "/d1/insights/settings", `{}`, shop),
			Entry("an option the rule excludes", "GET", "/d1/database?name=billing", "", shop),
			Entry("a path the rule excludes", "GET", "/d1/insights/queries", "", shop),
		)
	})

	It("does not let a rule permit all of Cloudflare's API", func() {
		for document, valid := range map[string]bool{
			`@id("a") permit (principal, action, resource == Worker::"app");`:      false,
			`@id("a") permit (principal, action in Action::"d1:write", resource);`: true,
			`@id("a") forbid (principal, action, resource);`:                       true,
		} {
			loaded, err := cedar.Load("policy.cedar", []byte(document))
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.RequireActions() == nil).To(Equal(valid), document)
		}
	})

	It("says which actions each rule is for", func() {
		loaded, err := cedar.Load("policy.cedar", []byte(`
@id("c") forbid (principal, action, resource);
@id("a") permit (principal, action == Action::"one", resource);
@id("b") permit (principal, action in [Action::"two", Action::"three"], resource);
@id("d") forbid (principal, action in Action::"group", resource);
@id("e") permit (principal is Person, action == Action::"one", resource);
@id("f") permit (principal is Person in Group::"g", action == Action::"one", resource);
@id("g") permit (principal == Workload::"w", action == Action::"one", resource);
@id("h") permit (principal in Group::"g", action == Action::"one", resource);`))
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.Scopes()).To(Equal([]cedar.Scope{
			{ID: "a", Permit: true, Actions: []string{"one"}},
			{ID: "b", Permit: true, Actions: []string{"two", "three"}},
			{ID: "c", Every: true},
			{ID: "d", Actions: []string{"group"}},
			{ID: "e", Permit: true, Actions: []string{"one"}, Principal: "Person"},
			{ID: "f", Permit: true, Actions: []string{"one"}, Principal: "Person"},
			{ID: "g", Permit: true, Actions: []string{"one"}, Principal: "Workload"},
			{ID: "h", Permit: true, Actions: []string{"one"}},
		}))
	})

	It("refuses a caller without a subject", func() {
		_, err := policies.Authorize(&identity.Caller{}, upload())
		Expect(err).To(MatchError(ContainSubstring("subject")))
	})

	DescribeTable("does not load",
		func(document, reason string) {
			_, err := cedar.Load("policy.cedar", []byte(document))
			Expect(err).To(MatchError(ContainSubstring(reason)))
		},
		Entry("nothing", "", "no policies"),
		Entry("a rule without an id", "permit (principal, action, resource);", "no @id"),
		Entry("two rules with one id", `@id("a") permit (principal, action, resource); @id("a") forbid (principal, action, resource);`, "used twice"),
		Entry("a syntax error", `@id("a") permit (principal`, "read policies"),
	)
})
