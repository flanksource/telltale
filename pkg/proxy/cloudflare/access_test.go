package cloudflare_test

import (
	"encoding/json"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
)

func TestCloudflare(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Cloudflare API access")
}

const (
	account  = "0123456789abcdef0123456789abcdef"
	accounts = "/client/v4/accounts/" + account
	database = "8dd73741-d5a8-491d-b9ab-7dd272b89cb8"
)

func request(method, target, body string) cloudflare.Request {
	r := cloudflare.Request{Method: method, Target: target}
	if body != "" {
		Expect(json.Unmarshal([]byte(body), &r.Body)).To(Succeed())
	}
	return r
}

func upload(metadata string) cloudflare.Request {
	return request("POST", accounts+"/workers/scripts/app/versions?bindings_inherit=strict", metadata)
}

var _ = Describe("Decode", func() {
	worker := cloudflare.Resource{Type: "Worker", ID: "app"}

	DescribeTable("names what Wrangler asks for",
		func(method, target, body string, want cloudflare.Access) {
			access, err := cloudflare.Decode(account, request(method, target, body))
			Expect(err).NotTo(HaveOccurred())
			access.Details = nil
			Expect(access).To(Equal(want))
		},
		Entry("a database query", "POST", accounts+"/d1/database/"+database+"/query", `{"sql":"SELECT 1"}`,
			cloudflare.Access{Operation: "d1:query", Resource: cloudflare.Resource{Type: "D1Database", ID: database}}),
		Entry("an upload", "PUT", accounts+"/r2/buckets/files/objects/releases/v1/a.txt", "",
			cloudflare.Access{Operation: "r2:put", Resource: cloudflare.Resource{Type: "Bucket", ID: "files"}, Key: "releases/v1/a.txt"}),
		Entry("a bucket", "GET", accounts+"/r2/buckets/files", "",
			cloudflare.Access{Operation: "r2:read", Resource: cloudflare.Resource{Type: "Bucket", ID: "files"}}),
		Entry("a Worker", "GET", accounts+"/workers/services/app", "", cloudflare.Access{Operation: "worker:read", Resource: worker}),
		Entry("its settings", "GET", accounts+"/workers/scripts/app/settings", "", cloudflare.Access{Operation: "worker:read", Resource: worker}),
		Entry("the list of Workers", "GET", accounts+"/workers/scripts", "",
			cloudflare.Access{Operation: "account:list-workers", Resource: cloudflare.Resource{Type: "Account", ID: account}}),
		Entry("a list of static files", "POST", accounts+"/workers/scripts/app/assets-upload-session", `{"manifest":{}}`,
			cloudflare.Access{Operation: "worker:upload-assets", Resource: worker}),
		Entry("a deployment", "POST", accounts+"/workers/scripts/app/deployments", `{"strategy":"percentage","versions":[]}`,
			cloudflare.Access{Operation: "worker:deploy", Resource: worker}),
		Entry("a deployment, as Wrangler writes it since it defers the code of Durable Objects", "POST", accounts+"/workers/scripts/app/deployments",
			`{"strategy":"percentage","versions":[],"annotations":{},"code_update_strategy":{"mode":"deferred","max_delay":300}}`,
			cloudflare.Access{Operation: "worker:deploy", Resource: worker}),
		Entry("code that goes live at once, and when Durable Objects take it", "PUT", accounts+"/workers/scripts/app", `{"bindings":[],"code_update_strategy":{"mode":"immediate"}}`,
			cloudflare.Access{Operation: "worker:replace", Resource: worker}),
		Entry("schedules", "PUT", accounts+"/workers/scripts/app/schedules", `[{"cron":"0 3 * * *"}]`,
			cloudflare.Access{Operation: "worker:schedule", Resource: worker}),
		Entry("settings", "PATCH", accounts+"/workers/scripts/app/script-settings", `{"observability":{"enabled":true},"tags":[]}`,
			cloudflare.Access{Operation: "worker:configure", Resource: worker}),
		Entry("the account's workers.dev name", "GET", accounts+"/workers/subdomain", "",
			cloudflare.Access{Operation: "account:read-subdomain", Resource: cloudflare.Resource{Type: "Account", ID: account}}),
		Entry("a Worker, as newer Wranglers read it", "GET", accounts+"/workers/workers/app", "", cloudflare.Access{Operation: "worker:read", Resource: worker}),
		Entry("code that goes live at once", "PUT", accounts+"/workers/scripts/app?excludeScript=true&bindings_inherit=strict", `{"main_module":"index.js","bindings":[]}`,
			cloudflare.Access{Operation: "worker:replace", Resource: worker}),
		Entry("no workers.dev address", "POST", accounts+"/workers/scripts/app/subdomain", `{"enabled":false,"previews_enabled":false}`,
			cloudflare.Access{Operation: "worker:configure", Resource: worker}),
		Entry("a workers.dev address", "POST", accounts+"/workers/scripts/app/subdomain", `{"enabled":true,"previews_enabled":true}`,
			cloudflare.Access{Operation: "worker:configure", Resource: worker, Hostnames: []string{"workers.dev"}}),
		Entry("a preview address", "POST", accounts+"/workers/scripts/app/subdomain", `{"enabled":false,"previews_enabled":true}`,
			cloudflare.Access{Operation: "worker:configure", Resource: worker, Hostnames: []string{"workers.dev"}}),
		Entry("log destinations", "PATCH", accounts+"/workers/scripts/app/script-settings", `{"observability":{"enabled":true,"logs":{"destinations":["elsewhere"]}},"logpush":true}`,
			cloudflare.Access{Operation: "worker:configure", Resource: worker, Attachments: []string{"logpush", "telemetry:elsewhere"}}),
		Entry("domains", "PUT", accounts+"/workers/scripts/app/domains/records", `{"override_scope":true,"origins":[{"hostname":"app.example.com"}]}`,
			cloudflare.Access{Operation: "worker:set-domains", Resource: worker, Hostnames: []string{"app.example.com"}}),
		Entry("a zone by name", "GET", "/client/v4/zones?name=example.com&account.id="+account, "",
			cloudflare.Access{Operation: "zone:find", Resource: cloudflare.Resource{Type: "Zone", ID: "example.com"}}),
		Entry("a zone's routes", "GET", "/client/v4/zones/"+account+"/workers/routes", "",
			cloudflare.Access{Operation: "zone:read-routes", Resource: cloudflare.Resource{Type: "Zone", ID: account}}),
	)

	It("lists everything outside the Worker that a version attaches", func() {
		access, err := cloudflare.Decode(account, upload(`{"main_module":"index.js","bindings":[
			{"name":"A","type":"plain_text","text":"x"},
			{"name":"B","type":"durable_object_namespace","class_name":"Own"},
			{"name":"C","type":"durable_object_namespace","class_name":"Room","script_name":"other"},
			{"name":"D","type":"d1","id":"`+database+`"},
			{"name":"E","type":"r2_bucket","bucket_name":"files"},
			{"name":"F","type":"service","service":"billing"},
			{"name":"G","type":"send_email","allowed_sender_addresses":["a@example.com"]},
			{"name":"H","type":"send_email","destination_address":"b@example.com"},
			{"name":"K","type":"r2_bucket","bucket_name":"files","jurisdiction":"eu"},
			{"name":"L","type":"service","service":"billing","environment":"staging","entrypoint":"Admin"},
			{"name":"M","type":"ratelimit","namespace_id":"1001","simple":{"limit":1,"period":60}},
			{"name":"I","type":"assets"},
			{"name":"J","type":"images"}
		],"tail_consumers":[{"service":"spy"},{"service":"spy","environment":"staging"}],"observability":{"traces":{"destinations":["tempo"]}},
			"keep_bindings":["plain_text","json","secret_text","secret_key"],"annotations":{"workers/alias":"next"}}`))
		Expect(err).NotTo(HaveOccurred())
		access.Details = nil
		Expect(access).To(Equal(cloudflare.Access{
			Operation: "worker:upload", Resource: worker,
			Attachments: []string{"d1:" + database, "durable-object:other", "email-to:*", "email-to:b@example.com", "email:*", "email:a@example.com", "images",
				"r2:eu/files", "r2:files", "ratelimit:1001", "service:billing", "service:billing@staging#Admin", "service:spy", "service:spy@staging", "telemetry:tempo"},
			Hostnames: []string{"workers.dev"},
		}))
	})

	DescribeTable("names the database a version attaches, however Wrangler writes it",
		func(field string) {
			access, err := cloudflare.Decode(account, upload(`{"bindings":[{"name":"D","type":"d1","`+field+`":"`+database+`"}]}`))
			Expect(err).NotTo(HaveOccurred())
			Expect(access.Attachments).To(Equal([]string{"d1:" + database}))
		},
		Entry("before Wrangler 4.170", "id"),
		Entry("since Wrangler 4.170", "database_id"),
	)

	DescribeTable("refuses a version it cannot fully judge",
		func(metadata, reason string) {
			_, err := cloudflare.Decode(account, upload(metadata))
			Expect(err).To(MatchError(ContainSubstring(reason)))
		},
		Entry("an unknown binding", `{"bindings":[{"name":"X","type":"secrets_store_secret","store_id":"s","secret_name":"n"}]}`, `binding type "secrets_store_secret"`),
		Entry("an unknown binding field", `{"bindings":[{"name":"X","type":"d1","id":"i","database_name":"j"}]}`, `"database_name"`),
		Entry("a database named twice", `{"bindings":[{"name":"X","type":"d1","id":"i","database_id":"i"}]}`, `both "id" and "database_id"`),
		Entry("an empty database_id", `{"bindings":[{"name":"X","type":"d1","database_id":""}]}`, `"database_id"`),
		Entry("a database_id written differently", `{"bindings":[{"name":"X","type":"d1","database_id":"8DD73741-D5A8-491D-B9AB-7DD272B89CB8"}]}`, "lowercase"),
		Entry("a differently cased field", `{"bindings":[{"name":"X","type":"d1","id":"i","ID":"j"}]}`, `"ID"`),
		Entry("a binding without its target", `{"bindings":[{"name":"X","type":"d1"}]}`, `"id"`),
		Entry("an unknown setting", `{"bindings":[],"dispatch":{}}`, `"dispatch"`),
		Entry("another Worker's Durable Objects", `{"bindings":[],"migrations":{"new_tag":"v2","steps":[{"transferred_classes":[{"from":"A","from_script":"other","to":"A"}]}]}}`, `"transferred_classes"`),
		Entry("deleting Durable Objects and their data", `{"bindings":[],"migrations":{"new_tag":"v2","steps":[{"deleted_classes":["Room"]}]}}`, "deleted_classes"),
		Entry("keeping a database it does not name", `{"bindings":[],"keep_bindings":["d1"]}`, `"d1"`),
		Entry("a database whose id is written differently", `{"bindings":[{"name":"X","type":"d1","id":"8DD73741-D5A8-491D-B9AB-7DD272B89CB8"}]}`, "lowercase"),
		Entry("a namespace whose id is written differently", `{"bindings":[{"name":"X","type":"kv_namespace","namespace_id":"ABC"}]}`, "lowercase"),
		Entry("an unknown telemetry setting", `{"bindings":[],"observability":{"logs":{"forward":"x"}}}`, `"forward"`),
		Entry("an unknown placement", `{"bindings":[],"placement":{"near":"x"}}`, `"near"`),
		Entry("an unknown limit", `{"bindings":[],"limits":{"money":1}}`, `"money"`),
		Entry("an unknown way to update code", `{"bindings":[],"code_update_strategy":{"script":"other"}}`, `"script"`),
		Entry("an unknown file setting", `{"bindings":[],"assets":{"config":{"origin":"x"}}}`, `"origin"`),
		Entry("an unknown annotation", `{"bindings":[],"annotations":{"workers/owner":"x"}}`, `"workers/owner"`),
		Entry("bindings that are not a list", `{"bindings":{"type":"d1"}}`, "bindings"),
		Entry("no metadata", `null`, "metadata"),
	)

	DescribeTable("says how to read a body, whatever the request claims it is",
		func(method, target string, want cloudflare.BodyKind) {
			Expect(cloudflare.Body(account, method, target)).To(Equal(want))
		},
		Entry("a read", "GET", accounts+"/workers/services/app", cloudflare.BodyNone),
		Entry("a query", "POST", accounts+"/d1/database/"+database+"/query", cloudflare.BodyJSON),
		Entry("a new Worker", "PUT", accounts+"/workers/scripts/app", cloudflare.BodyVersion),
		Entry("a new version", "POST", accounts+"/workers/scripts/app/versions", cloudflare.BodyVersion),
		Entry("an object", "PUT", accounts+"/r2/buckets/files/objects/releases/a.json", cloudflare.BodyObject),
	)

	It("does not say how to read a request it does not know", func() {
		_, err := cloudflare.Body(account, "POST", accounts+"/tokens")
		Expect(err).To(MatchError(ContainSubstring("not a request")))
	})

	DescribeTable("refuses a request that leaves something unsaid",
		func(method, target, body, reason string) {
			_, err := cloudflare.Decode(account, request(method, target, body))
			Expect(err).To(MatchError(ContainSubstring(reason)))
		},
		Entry("whether previews stay on", "POST", accounts+"/workers/scripts/app/subdomain", `{"enabled":false}`, "previews_enabled"),
		Entry("an unknown way to update code", "POST", accounts+"/workers/scripts/app/deployments", `{"versions":[],"code_update_strategy":{"script":"other"}}`, `"script"`),
		Entry("which bindings a version inherits", "POST", accounts+"/workers/scripts/app/versions?bindings_inherit=all", `{"bindings":[]}`, "bindings_inherit"),
		Entry("a hostname in another case", "PUT", accounts+"/workers/scripts/app/domains/records", `{"origins":[{"hostname":"WWW.example.com"}]}`, "lowercase"),
		Entry("a hostname with its root dot", "PUT", accounts+"/workers/scripts/app/domains/records", `{"origins":[{"hostname":"www.example.com."}]}`, "lowercase"),
		Entry("a database in another case", "POST", accounts+"/d1/database/8DD73741-D5A8-491D-B9AB-7DD272B89CB8/query", `{"sql":"SELECT 1"}`, "lowercase"),
	)

	DescribeTable("refuses what it does not recognise",
		func(method, target string) {
			_, err := cloudflare.Decode(account, request(method, target, ""))
			Expect(err).To(HaveOccurred())
		},
		Entry("another account", "GET", "/client/v4/accounts/ffffffffffffffffffffffffffffffff/workers/scripts"),
		Entry("reading an object", "GET", accounts+"/r2/buckets/files/objects/releases/a"),
		Entry("creating a token", "POST", accounts+"/tokens"),
		Entry("the user", "GET", "/client/v4/user"),
		Entry("an unexpected option", "GET", accounts+"/workers/services/app?expand=script"),
		Entry("a repeated option", "GET", "/client/v4/zones?name=a.com&name=b.com&account.id="+account),
		Entry("zones of another account", "GET", "/client/v4/zones?name=a.com&account.id=other"),
	)

	DescribeTable("refuses a path another reader could take differently",
		func(target string) {
			_, err := cloudflare.Decode(account, request("PUT", target, ""))
			Expect(err).To(MatchError(ContainSubstring("path")))
		},
		Entry("going up", accounts+"/r2/buckets/files/objects/releases/../private/a"),
		Entry("a single dot", accounts+"/r2/buckets/files/objects/./releases/a"),
		Entry("an encoded slash", accounts+"/r2/buckets/files/objects/releases%2Fa"),
		Entry("encoded dots", accounts+"/r2/buckets/files/objects/releases/%2e%2e/a"),
		Entry("double encoding", accounts+"/r2/buckets/files/objects/releases/%252e%252e/a"),
		Entry("an empty segment", accounts+"/r2/buckets/files/objects//releases/a"),
		Entry("a trailing slash", accounts+"/r2/buckets/files/objects/releases/"),
		Entry("a backslash", accounts+`/r2/buckets/files/objects/releases\a`),
		Entry("a character some encoders escape", accounts+"/r2/buckets/files/objects/releases/a!b"),
		Entry("a fragment", accounts+"/r2/buckets/files/objects/releases/a#b"),
	)
})
