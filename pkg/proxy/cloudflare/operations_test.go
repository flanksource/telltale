package cloudflare_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
)

var _ = Describe("Operations", func() {
	const zone = "/client/v4/zones/" + account

	It("finds each one by its own path, and by no other's", func() {
		names := map[string]string{}
		for _, operation := range cloudflare.Operations {
			if route, read := cloudflare.RouteOf(operation.Method, operation.Path); read {
				Expect(operation.Name).To(Equal(route.Name))
				continue
			}
			Expect(names).NotTo(HaveKey(operation.Name), "%s %s", operation.Method, operation.Path)
			names[operation.Name] = operation.Path
			parts := strings.Split(operation.Path, "/")
			parts[1] = account
			body := ""
			for i, part := range parts {
				if part == "{}" {
					parts[i] = "x9"
				}
			}
			if operation.Method != "GET" {
				body = `{"name":"n","hostname":"h.example.com","pattern":"h.example.com/*"}`
			}
			access, err := cloudflare.Decode(account, request(operation.Method, "/client/v4/"+strings.Join(parts, "/"), body))
			Expect(err).NotTo(HaveOccurred(), "%s %s", operation.Method, operation.Path)
			Expect(access.Operation).To(Equal(operation.Name))
			Expect(access.Details.Groups).To(Equal(append(strings.Fields(operation.Groups), endpoint.MethodGroup(operation.Method))))
		}
		Expect(len(names)).To(BeNumerically(">", 3000))
	})

	It("lets a permission to read change nothing", func() {
		for _, operation := range cloudflare.Operations {
			for _, group := range strings.Fields(operation.Groups) {
				if strings.HasSuffix(group, ":read") || strings.HasSuffix(group, ":readonly") {
					Expect(operation.Method).To(Equal("GET"), "%s in %s", operation.Name, group)
				}
			}
		}
	})

	DescribeTable("names what a request does, and to what",
		func(method, target, body, name string, resource cloudflare.Resource, group string) {
			access, err := cloudflare.Decode(account, request(method, target, body))
			Expect(err).NotTo(HaveOccurred())
			Expect(access.Operation).To(Equal(name))
			Expect(access.Resource).To(Equal(resource))
			Expect(access.Details.Groups).To(ContainElement(group))
		},
		Entry("listing databases", "GET", accounts+"/d1/database?per_page=10", "", "d1:database:list", cloudflare.Resource{Type: "Account", ID: account}, "d1:metadata:read"),
		Entry("creating a database", "POST", accounts+"/d1/database", `{"name":"shop"}`, "d1:database:create", cloudflare.Resource{Type: "D1Database", ID: "new"}, "d1:write"),
		Entry("exporting one", "POST", accounts+"/d1/database/"+database+"/export", `{"output_format":"polling"}`, "d1:database:export:create", cloudflare.Resource{Type: "D1Database", ID: database}, "d1:write"),
		Entry("querying one", "POST", accounts+"/d1/database/"+database+"/query", `{"sql":"SELECT 1"}`, "d1:query", cloudflare.Resource{Type: "D1Database", ID: database}, "d1:write"),
		Entry("setting a secret", "PUT", accounts+"/workers/scripts/app/secrets", `{"name":"KEY","text":"x","type":"secret_text"}`, "workers:scripts:secrets:put", cloudflare.Resource{Type: "Worker", ID: "app"}, "workers:scripts:write"),
		Entry("deleting a Worker", "DELETE", accounts+"/workers/scripts/app", "", "workers:scripts:delete", cloudflare.Resource{Type: "Worker", ID: "app"}, "workers:scripts:write"),
		Entry("creating an MCP portal", "POST", accounts+"/access/ai-controls/mcp/portals", `{"id":"p"}`, "access:ai-controls:mcp:portals:create", cloudflare.Resource{Type: "Account", ID: account}, "mcp:portals:write"),
		Entry("reading a zone", "GET", zone, "", "zone:get", cloudflare.Resource{Type: "Zone", ID: account}, "dns:read"),
		Entry("changing a DNS record", "PATCH", zone+"/dns_records/r1", `{"content":"192.0.2.1"}`, "dns_records:patch", cloudflare.Resource{Type: "Zone", ID: account}, "dns:write"),
		Entry("deploying a Worker", "POST", accounts+"/workers/scripts/app/deployments", `{"strategy":"percentage","versions":[]}`, "worker:deploy", cloudflare.Resource{Type: "Worker", ID: "app"}, "workers:scripts:write"),
		Entry("a request that Cloudflare does not describe", "GET", accounts+"/workers/services/app", "", "worker:read", cloudflare.Resource{Type: "Worker", ID: "app"}, "workers:scripts:read"),
	)

	It("knows a new database by its name", func() {
		access, err := cloudflare.Decode(account, request("POST", accounts+"/d1/database", `{"name":"shop"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(access.Databases).To(Equal(map[string]string{"new": "shop"}))
		Expect(access.String()).To(Equal("d1:database:create D1Database new (shop)"))
		Expect(access.DatabaseIDs()).To(BeEmpty())
		_, err = cloudflare.Decode(account, request("POST", accounts+"/d1/database", `{}`))
		Expect(err).To(MatchError(ContainSubstring("needs a name")))
	})

	DescribeTable("says where a Worker would answer",
		func(method, target, body string, hostnames ...string) {
			access, err := cloudflare.Decode(account, request(method, target, body))
			Expect(err).NotTo(HaveOccurred())
			Expect(access.Hostnames).To(Equal(hostnames))
		},
		Entry("on a domain", "PUT", accounts+"/workers/domains", `{"hostname":"a.example.com","service":"app"}`, "a.example.com"),
		Entry("on a route", "POST", zone+"/workers/routes", `{"pattern":"https://a.example.com/api/*","script":"app"}`, "a.example.com"),
		Entry("on a changed route", "PUT", zone+"/workers/routes/r1", `{"pattern":"*.example.com/*","script":"app"}`, "*.example.com"),
		Entry("on workers.dev", "PUT", accounts+"/workers/subdomain", `{"subdomain":"acme"}`, "workers.dev"),
	)

	It("shows a policy what the body says, but no secret", func() {
		access, err := cloudflare.Decode(account, request("PUT", accounts+"/workers/scripts/app/secrets?x=1&token=hush", `{
			"name":"KEY","text":"hush","type":"secret_text","client_secret":"hush","settings":{"mode":"on","n":3,"on":true,"apiToken":"hush"},
			"rules":[{"id":"r1","password":"hush"}],"webhook":"https://hooks.example.com/hush","credentials":{"user":"hush"},"none":null,
			"long":"`+strings.Repeat("hush", 100)+`"}`))
		Expect(err).NotTo(HaveOccurred())
		Expect(access.Details.Body).To(Equal(map[string]string{
			"name": "KEY", "type": "secret_text", "settings.mode": "on", "settings.n": "3", "settings.on": "true", "rules.0.id": "r1",
		}))
		Expect(access.Details.Fields).To(Equal([]string{"client_secret", "credentials", "long", "name", "none", "rules", "settings", "text", "type", "webhook"}))
		Expect(access.Details.Query).To(Equal(map[string]string{"x": "1"}))
		Expect(access.Details.Path).To(Equal("workers/scripts/app/secrets"))
		Expect(access.String()).NotTo(ContainSubstring("hush"))
	})

	DescribeTable("refuses",
		func(method, target, body, reason string) {
			_, err := cloudflare.Decode(account, request(method, target, body))
			Expect(err).To(MatchError(ContainSubstring(reason)))
		},
		Entry("another account", "GET", "/client/v4/accounts/ffffffffffffffffffffffffffffffff/d1/database", "", "not the one this gateway serves"),
		Entry("a field that could pass for another", "POST", accounts+"/d1/database", `{"name":"shop","a.b":"x"}`, `"a.b"`),
		Entry("an option given twice", "GET", accounts+"/d1/database?name=a&name=b", "", "repeated"),
		Entry("a database whose ID is written differently", "DELETE", accounts+"/d1/database/8DD73741-D5A8-491D-B9AB-7DD272B89CB8", "", "lowercase"),
		Entry("a hostname that is written differently", "PUT", accounts+"/workers/domains", `{"hostname":"A.example.com"}`, "lowercase"),
		Entry("creating a token", "POST", accounts+"/tokens", `{}`, "not a request"),
		Entry("inviting a member", "POST", accounts+"/members", `{}`, "not a request"),
		Entry("changing who may do what", "PUT", accounts+"/iam/user_groups/g/members", `[]`, "not a request"),
		Entry("the account itself", "DELETE", "/client/v4/accounts/"+account, "", "not a request"),
		Entry("the zone itself", "DELETE", zone, "", "not a request"),
		Entry("changing the zone itself", "PATCH", zone, `{"paused":true}`, "not a request"),
		Entry("keys for R2", "POST", accounts+"/r2/temp-access-credentials", `{}`, "not a request"),
		Entry("deploying from a repository", "POST", accounts+"/builds/triggers", `{}`, "not a request"),
		Entry("changing a Worker by its ID", "PATCH", accounts+"/workers/workers/0a1b", `{}`, "not a request"),
		Entry("a version it does not read", "POST", accounts+"/workers/workers/0a1b/versions", `{"bindings":[]}`, "not a request"),
		Entry("code without its bindings", "PUT", accounts+"/workers/scripts/app/content", "", "not a request"),
		Entry("bindings in an upload", "PATCH", accounts+"/workers/scripts/app/settings", "", "not a request"),
		Entry("the user", "GET", "/client/v4/user/tokens", "", "not a request"),
	)

	It("sends on a body as it was judged, or none", func() {
		for sent, want := range map[string]string{`{ "name": "shop" }`: `{"name":"shop"}`, "": ""} {
			r := httptest.NewRequest(http.MethodPost, "https://api.cloudflare.com"+accounts+"/queues", strings.NewReader(sent))
			_, out, err := cloudflare.Read(account, r)
			Expect(err).NotTo(HaveOccurred())
			var text []byte
			if out.Body != nil {
				text, err = io.ReadAll(out.Body)
				Expect(err).NotTo(HaveOccurred())
			}
			Expect(string(text)).To(Equal(want))
		}
	})

	It("refuses a header whose loss would change the request, and a body that is not JSON", func() {
		r := httptest.NewRequest(http.MethodDelete, "https://api.cloudflare.com"+accounts+"/r2/buckets/files", http.NoBody)
		r.Header.Set("Cf-R2-Jurisdiction", "eu")
		_, _, err := cloudflare.Read(account, r)
		Expect(err).To(MatchError(ContainSubstring("cf-r2-jurisdiction")))

		r = httptest.NewRequest(http.MethodPost, "https://api.cloudflare.com"+accounts+"/queues", strings.NewReader("a=b"))
		_, _, err = cloudflare.Read(account, r)
		Expect(err).To(MatchError(ContainSubstring("not JSON")))
	})
})

func BenchmarkDecode(b *testing.B) {
	for b.Loop() {
		_, _ = cloudflare.Decode(account, cloudflare.Request{Method: "GET", Target: accounts + "/d1/database"})
	}
}
