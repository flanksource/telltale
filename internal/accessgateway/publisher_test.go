package accessgateway_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/flanksource/commons-db/cloud/cloudflare"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"golang.org/x/oauth2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/flanksource/telltale/internal/accessgateway"
	"github.com/flanksource/telltale/internal/accessresources"
	"github.com/flanksource/telltale/pkg/access"
)

const (
	apiSpec = `type: cloudflare, password: {valueFrom: {secretKeyRef: {name: keys, key: api}}}`
	worker  = "ai-gateway"
)

// uploaded is a version of a Worker.
type uploaded struct {
	Modules []struct {
		Name    string `json:"name"`
		Content string `json:"content_base64"`
	} `json:"modules"`
	Bindings []cloudflare.Binding `json:"bindings"`
}

func (u uploaded) text(name string) string {
	for _, one := range u.Bindings {
		if one.Name == name && one.Text != nil {
			return *one.Text
		}
	}
	return ""
}

func (u uploaded) policies() []access.AccessPolicy {
	GinkgoHelper()
	for _, one := range u.Modules {
		if one.Name == "policies.yaml" {
			text, err := base64.StdEncoding.DecodeString(one.Content)
			Expect(err).NotTo(HaveOccurred())
			read, err := access.Load(text)
			Expect(err).NotTo(HaveOccurred())
			return read
		}
	}
	Fail("the version has no policies.yaml")
	return nil
}

// account is an account at Cloudflare with one zone and one store.
type account struct {
	mu       sync.Mutex
	workers  map[string]bool
	versions []uploaded
	live     int
	domains  map[string]string
	secrets  map[string]string
	calls    []string
	// broken are versions that do not answer, by how many there were before.
	broken map[int]bool
	// refuse has the API refuse whatever has this in its line.
	refuse string
	tokens []string
}

func (a *account) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokens = append(a.tokens, r.Header.Get("Authorization"))
	line := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/accounts/acme")
	if r.Method != http.MethodGet {
		a.calls = append(a.calls, line)
	}
	say := func(status int, result any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": status < 300, "errors": []any{map[string]any{"code": 1, "message": "no"}}, "result": result})
	}
	if a.refuse != "" && strings.Contains(line, a.refuse) {
		say(http.StatusForbidden, nil)
		return
	}
	last := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	var body map[string]any
	first := r.URL.Query().Get("page") == "" || r.URL.Query().Get("page") == "1"
	switch {
	case line == "GET /secrets_store/stores":
		found := []any{}
		if first {
			found = append(found, map[string]string{"id": "store-1", "name": "telltale"})
		}
		say(200, found)
	case line == "GET /zones":
		found := []any{}
		if first {
			found = append(found, map[string]string{"id": "zone-1", "name": "example.com"})
		}
		say(200, found)
	case strings.HasPrefix(line, "GET /secrets_store/stores/store-1/secrets"):
		found := []any{}
		for name := range a.secrets {
			if first {
				found = append(found, map[string]string{"id": name, "name": name})
			}
		}
		say(200, found)
	case line == "POST /secrets_store/stores/store-1/secrets":
		var made []map[string]any
		_ = json.NewDecoder(r.Body).Decode(&made)
		a.secrets[made[0]["name"].(string)] = made[0]["value"].(string)
		say(200, nil)
	case r.Method == http.MethodPatch && strings.Contains(line, "/secrets/"):
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.secrets[last] = body["value"].(string)
		say(200, nil)
	case r.Method == http.MethodDelete && strings.Contains(line, "/secrets/"):
		delete(a.secrets, last)
		say(200, nil)
	case line == "GET /workers/domains":
		found := []any{}
		if at := r.URL.Query().Get("hostname"); a.domains[at] != "" {
			found = append(found, map[string]string{"id": at, "hostname": at, "service": a.domains[at]})
		}
		say(200, found)
	case line == "PUT /workers/domains":
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.domains[body["hostname"].(string)] = body["service"].(string)
		say(200, nil)
	case r.Method == http.MethodDelete && strings.Contains(line, "/workers/domains/"):
		delete(a.domains, last)
		say(200, nil)
	case line == "POST /workers/workers":
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.workers[body["name"].(string)] = true
		say(200, body)
	case strings.HasSuffix(line, "/versions"):
		var version uploaded
		_ = json.NewDecoder(r.Body).Decode(&version)
		a.versions = append(a.versions, version)
		say(200, map[string]string{"id": fmt.Sprint("v", len(a.versions))})
	case strings.HasSuffix(line, "/deployments"):
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = fmt.Sscanf(body["versions"].([]any)[0].(map[string]any)["version_id"].(string), "v%d", &a.live)
		say(200, nil)
	case strings.Contains(line, "/workers/workers/"):
		if !a.workers[last] {
			say(404, nil)
			return
		}
		if r.Method == http.MethodDelete {
			delete(a.workers, last)
			a.live = 0
		}
		say(200, map[string]string{"id": last, "name": last})
	default:
		say(404, nil)
	}
}

// health is what the address of the gateway answers.
func (a *account) health(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.live == 0 || a.domains["gateway.example.com"] != worker || a.broken[a.live] {
		http.Error(w, "the gateway cannot start; see its log", http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "release": a.versions[a.live-1].text("RELEASE")})
}

func (a *account) running() uploaded {
	GinkgoHelper()
	a.mu.Lock()
	defer a.mu.Unlock()
	Expect(a.live).NotTo(BeZero(), "nothing is deployed")
	return a.versions[a.live-1]
}

// with looks at the account while nothing changes it.
func with[T any](a *account, look func() T) T {
	a.mu.Lock()
	defer a.mu.Unlock()
	return look()
}

func (a *account) deployed() int { return with(a, func() int { return len(a.versions) }) }

var _ = Describe("a gateway at Cloudflare", func() {
	var (
		w         *world
		at        *account
		publisher *accessgateway.Publisher
		stop      func()
	)
	BeforeEach(func() {
		w = newWorld()
		w.settings["CLOUDFLARE_ACCOUNT"], w.settings["CLOUDFLARE_CONNECTION"], w.settings["CLOUDFLARE_ZONE"] = "acme", "api", "example.com"
		w.settings["CLOUDFLARE_STORE"], w.settings["WORKER"] = "telltale", worker
		at = &account{workers: map[string]bool{}, domains: map[string]string{}, secrets: map[string]string{}, broken: map[int]bool{}}
		w.answer("gateway.example.com", at.health)
		w.key("api", "api-token")
	})

	run := func(options accessgateway.Options) {
		GinkgoHelper()
		server := httptest.NewServer(at)
		DeferCleanup(server.Close)
		files := GinkgoT().TempDir()
		for _, name := range []string{"access-gateway.js", "access-gateway.wasm"} {
			Expect(os.WriteFile(filepath.Join(files, name), []byte(name), 0o600)).To(Succeed())
		}
		var err error
		publisher, err = accessgateway.NewPublisher(accessgateway.PublisherOptions{Options: options, Files: files, Patience: 200 * time.Millisecond,
			Cloudflare: func(account, token string) (*cloudflare.Client, error) {
				return cloudflare.New(cloudflare.Options{AccountID: account, Token: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token}), Endpoint: server.URL})
			}})
		Expect(err).NotTo(HaveOccurred())
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = publisher.Run(ctx) }()
		stop = func() { cancel(); <-done }
		DeferCleanup(func() {
			stop()
			Expect(publisher.Close(context.Background())).To(Succeed())
		})
	}
	start := func(objects ...*unstructured.Unstructured) {
		GinkgoHelper()
		run(w.options(append(objects, connection("api", apiSpec))...))
	}
	health := func() int {
		recorder := httptest.NewRecorder()
		publisher.ServeHTTP(recorder, httptest.NewRequest("GET", "/health", nil))
		return recorder.Code
	}
	state := func() map[string]any {
		object, err := w.resources.Resource(accessgateway.AccessGateways).Namespace("ai").Get(context.Background(), "ai", metav1.GetOptions{})
		if err != nil {
			return map[string]any{"error": err.Error()}
		}
		found, _, _ := unstructured.NestedMap(object.Object, "status", "cloudflare")
		return found
	}
	problem := func() string { return fmt.Sprint(state()["problem"]) }
	patch := func(document string) {
		GinkgoHelper()
		_, err := w.resources.Resource(accessgateway.AccessGateways).Namespace("ai").Patch(context.Background(), "ai", types.MergePatchType, []byte(document), metav1.PatchOptions{}, "status")
		Expect(err).NotTo(HaveOccurred())
	}
	change := func(object *unstructured.Unstructured) {
		GinkgoHelper()
		kind, namespace := accessresources.Connections, "ai"
		if object.GetKind() == access.Kind {
			kind, namespace = accessresources.AccessPolicies, "access"
		}
		_, err := w.resources.Resource(kind).Namespace(namespace).Update(context.Background(), object, metav1.UpdateOptions{})
		Expect(err).NotTo(HaveOccurred())
	}

	It("publishes the roles that it can serve, with their credentials stored apart", func() {
		start(policyOf("ai", 1, invoices, orders, claude), connection("billing", billingSpec), connection("orders", ordersSpec), connection("writing", writingSpec))
		Eventually(health).Should(Equal(200))
		live := at.running()
		read := live.policies()
		Expect(read).To(HaveLen(1))
		Expect([]string{read[0].Spec.Roles[0].Name, read[0].Spec.Roles[1].Name}).To(Equal([]string{"invoices", "claude"}))
		Expect(w.reason("orders")()).To(ContainSubstring("a gateway at Cloudflare cannot reach"))
		Expect(w.reason("invoices")()).To(Equal("ready"))

		var credentials map[string]map[string]string
		Expect(json.Unmarshal([]byte(live.text("CREDENTIALS")), &credentials)).To(Succeed())
		Expect(credentials).To(HaveLen(2))
		values := map[string]string{}
		for name, one := range credentials {
			for _, bound := range live.Bindings {
				if bound.Name == one["secret"] {
					Expect(bound.StoreID).To(Equal("store-1"))
					values[name+" "+one["origin"]+" "+one["header"]] = with(at, func() string { return at.secrets[bound.SecretName] })
				}
			}
		}
		Expect(values).To(Equal(map[string]string{"billing https://billing.example.com Authorization": "Bearer billing-key", "writing https://api.anthropic.com X-Api-Key": "writing-key"}))
		Expect(at.domains).To(Equal(map[string]string{"gateway.example.com": worker}))
		Expect(live.text("GATEWAY") + " " + live.text("BROKER")).To(Equal(address + " " + broker))

		// What the broker signs about a role is the same for the policy without the others.
		var whole access.AccessPolicy
		one, err := accessresources.Decode(policyOf("ai", 1, invoices, orders, claude), access.Decode)
		Expect(err).NotTo(HaveOccurred())
		whole = *one
		for _, pair := range [][2]*access.Role{{&whole.Spec.Roles[0], &read[0].Spec.Roles[0]}, {&whole.Spec.Roles[2], &read[0].Spec.Roles[1]}} {
			wanted, err := pair[0].Digest()
			Expect(err).NotTo(HaveOccurred())
			Expect(pair[1].Digest()).To(Equal(wanted))
			rules, err := whole.RulesDigest(pair[0])
			Expect(err).NotTo(HaveOccurred())
			Expect(read[0].RulesDigest(pair[1])).To(Equal(rules))
		}
		for _, text := range []string{w.logged(), fmt.Sprint(state()), fmt.Sprint(w.serving()), fmt.Sprint(live.Bindings)} {
			Expect(text).NotTo(Or(ContainSubstring("-key\""), ContainSubstring("billing-key"), ContainSubstring("writing-key"), ContainSubstring("api-token")))
		}
	})

	It("makes a version only for what counts, also after it is started again", func() {
		options := w.options(policyOf("ai", 1, invoices), connection("billing", billingSpec), connection("api", apiSpec))
		run(options)
		Eventually(health).Should(Equal(200))
		changed := policyOf("ai", 1, invoices)
		changed.SetAnnotations(map[string]string{"note": "of no matter"})
		change(changed)
		Consistently(at.deployed, "500ms").Should(Equal(1))
		stop()
		run(options)
		Eventually(health).Should(Equal(200))
		Expect(at.deployed()).To(Equal(1))
		change(policyOf("ai", 1, strings.Replace(invoices, "methods: [GET, POST]", "methods: [GET]", 1)))
		Eventually(at.deployed).Should(Equal(2))
	})

	It("stores a changed key without another version", func() {
		start(policyOf("ai", 1, invoices), connection("billing", billingSpec))
		Eventually(health).Should(Equal(200))
		w.key("billing", "changed-key")
		w.later.Store(int64(2 * time.Minute))
		change(connection("api", apiSpec))
		Eventually(func() []string {
			return with(at, func() []string { return slices.Collect(maps(at.secrets)) })
		}).Should(Equal([]string{"Bearer changed-key"}))
		Expect(at.deployed()).To(Equal(1))
	})

	It("deletes a credential that no role needs, and refuses everything without a role", func() {
		start(policyOf("ai", 1, invoices, claude), connection("billing", billingSpec), connection("writing", writingSpec))
		Eventually(health).Should(Equal(200))
		change(policyOf("ai", 1, claude))
		Eventually(func() int { return with(at, func() int { return len(at.secrets) }) }).Should(Equal(1))
		change(policyOf("ai", 1, orders))
		Eventually(func() int { return with(at, func() int { return len(at.secrets) }) }).Should(BeZero())
		Expect(at.running().policies()).To(BeEmpty())
		Expect(at.workers).To(HaveKey(worker))
	})

	It("goes back to the version before when the new one does not answer", func() {
		at.broken[2] = true
		start(policyOf("ai", 1, invoices), connection("billing", billingSpec))
		Eventually(health).Should(Equal(200))
		change(policyOf("ai", 1, strings.Replace(invoices, "methods: [GET, POST]", "methods: [GET]", 1)))
		Eventually(problem).Should(ContainSubstring("the new version does not work, so the one before runs again"))
		Expect(health()).To(Equal(503))
		Expect(with(at, func() int { return at.live })).To(Equal(1))
		change(connection("api", apiSpec))
		Consistently(at.deployed, "500ms").Should(Equal(2), "it is not tried again at once")
		change(policyOf("ai", 1, invoices))
		Eventually(health).Should(Equal(200))
		Expect(problem()).To(BeEmpty())
	})

	DescribeTable("takes nothing over that it did not make", func(prepare func(), says string) {
		prepare()
		start(policyOf("ai", 1, invoices), connection("billing", billingSpec))
		Eventually(problem).Should(ContainSubstring(says))
		Expect(health()).To(Equal(503))
		Expect(with(at, func() []string { return at.calls })).To(BeEmpty())
		Eventually(w.reason("invoices")).Should(Equal("the gateway is not published yet"))
		patch(`{"status":{"withdrawn":"now"}}`)
		change(connection("api", apiSpec))
		Consistently(func() []string { return with(at, func() []string { return at.calls }) }, "300ms").Should(BeEmpty(), "nor deletes it")
	},
		Entry("a Worker", func() { at.workers[worker] = true }, "has the Worker ai-gateway already, which this gateway did not make"),
		Entry("an address", func() { at.domains["gateway.example.com"] = "shop" }, "is the address of the Worker shop, which this gateway did not make"),
		Entry("a secret", func() { at.secrets[accessgateway.SecretName(worker, "billing")] = "theirs" }, "already, which this gateway did not make"),
	)

	It("goes on from where another process stopped", func() {
		at.refuse = "/versions"
		options := w.options(policyOf("ai", 1, invoices), connection("billing", billingSpec), connection("api", apiSpec))
		run(options)
		Eventually(problem).Should(ContainSubstring("HTTP 403"))
		stop()
		with(at, func() bool { at.refuse = ""; return true })
		run(options)
		Eventually(health).Should(Equal(200))
	})

	It("takes everything down once it is withdrawn, and makes it again after", func() {
		start(policyOf("ai", 1, invoices), connection("billing", billingSpec))
		Eventually(health).Should(Equal(200))
		patch(`{"status":{"withdrawn":"now"}}`)
		Eventually(state).Should(BeEmpty())
		Expect(health()).To(Equal(503))
		Expect([]int{len(at.workers), len(at.domains), len(at.secrets)}).To(Equal([]int{0, 0, 0}))
		calls := with(at, func() []string { return slices.Clone(at.calls) })
		Expect(calls[len(calls)-3]).To(HavePrefix("DELETE /workers/domains/"), "the address goes first")
		patch(`{"status":{"withdrawn":null}}`)
		Eventually(health).Should(Equal(200))
	})

	It("goes on for a while with what is stored when a source is away, and not for ever", func() {
		start(policyOf("ai", 1, invoices, claude), connection("billing", `http: {url: "https://billing.example.com/api", bearer: {valueFrom: {secretKeyRef: {name: apart, key: billing}}}}`), connection("writing", writingSpec))
		Eventually(w.reason("invoices")).Should(ContainSubstring("Kubernetes answered NotFound"))
		w.secret("apart", "billing", "billing-key")
		w.later.Store(int64(time.Minute))
		change(connection("api", apiSpec))
		Eventually(w.reason("invoices")).Should(Equal("ready"))
		Expect(w.cluster.CoreV1().Secrets("ai").Delete(context.Background(), "apart", metav1.DeleteOptions{})).To(Succeed())
		w.later.Store(int64(5 * time.Minute))
		change(connection("api", apiSpec))
		Eventually(w.logged).Should(ContainSubstring(`"event":"kept"`))
		Expect(w.reason("invoices")()).To(Equal("ready"))
		w.later.Store(int64(20 * time.Minute))
		change(connection("api", apiSpec))
		Eventually(w.reason("invoices")).Should(ContainSubstring("Kubernetes answered NotFound"))
		Eventually(func() int { return with(at, func() int { return len(at.secrets) }) }).Should(Equal(1))
		Expect(w.reason("claude")()).To(Equal("ready"))
	})

	DescribeTable("leaves out a connection that a Worker cannot use", func(spec, says string) {
		start(policyOf("ai", 1, invoices), connection("billing", spec))
		Eventually(w.reason("invoices")).Should(ContainSubstring(says))
		Eventually(health).Should(Equal(200))
	},
		Entry("a certificate authority of its own", `http: {url: "https://billing.example.com/api", bearer: {valueFrom: {secretKeyRef: {name: keys, key: billing}}}, tls: {ca: {value: "-----BEGIN CERTIFICATE-----"}}}`, "a certificate of its own, which a gateway outside the cluster cannot use"),
		Entry("two headers", `http: {url: "https://billing.example.com/api", headers: [{name: X-One, valueFrom: {secretKeyRef: {name: keys, key: billing}}}, {name: X-Two, valueFrom: {secretKeyRef: {name: keys, key: orders}}}]}`, "more than one header"),
	)

	It("does not move to another account by itself", func() {
		options := w.options(policyOf("ai", 1, invoices), connection("billing", billingSpec), connection("api", apiSpec))
		run(options)
		Eventually(health).Should(Equal(200))
		stop()
		w.settings["CLOUDFLARE_ACCOUNT"] = "other"
		run(options)
		Eventually(problem).Should(ContainSubstring("delete the AccessGateway and make it again to move it"))
	})
})

// maps are the values of a map.
func maps(of map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for _, one := range of {
			if !yield(one) {
				return
			}
		}
	}
}
