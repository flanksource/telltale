package cedar_test

import (
	"encoding/json"
	"maps"
	"os"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
)

func TestCedar(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Cedar policies")
}

const (
	account  = "0123456789abcdef0123456789abcdef"
	database = "8dd73741-d5a8-491d-b9ab-7dd272b89cb8"
)

func claims(changes map[string]string) map[string]string {
	job := map[string]string{
		"sub": "repo:acme/app:environment:production", "repository_owner_id": "1", "repository_id": "10",
		"ref": "refs/heads/main", "environment": "production", "event_name": "workflow_dispatch",
		"workflow_ref": "acme/app/.github/workflows/deploy.yml@refs/heads/main",
	}
	maps.Copy(job, changes)
	return job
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
			decision, err := policies.Authorize(claims(nil), access)
			Expect(err).NotTo(HaveOccurred())
			Expect(decision.Allow).To(BeTrue(), request.Method+" "+request.Target)

			decision, err = policies.Authorize(claims(map[string]string{"repository_id": "11"}), access)
			Expect(err).NotTo(HaveOccurred())
			Expect(decision.Allow).To(BeFalse(), "another repository: "+request.Method+" "+request.Target)
		}
	})

	DescribeTable("refuses",
		func(changes map[string]string, access cloudflare.Access) {
			decision, err := policies.Authorize(claims(changes), access)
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

	It("names the rule that allowed a request", func() {
		Expect(policies.Authorize(claims(nil), upload())).To(Equal(cedar.Decision{Allow: true, Rules: []string{"app-deploys"}}))
	})

	It("refuses when a forbid rule cannot be evaluated", func() {
		job := claims(nil)
		delete(job, "event_name")
		Expect(policies.Authorize(job, upload())).To(Equal(cedar.Decision{Rules: []string{"no-pull-requests"}}))
	})

	It("refuses a caller without a subject", func() {
		_, err := policies.Authorize(map[string]string{}, upload())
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
