package accessgateway_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/flanksource/commons-db/connection/plugin"
	"github.com/flanksource/commons-db/connection/plugin/plugintest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	kubetesting "k8s.io/client-go/testing"

	"github.com/flanksource/telltale/internal/accessgateway"
	"github.com/flanksource/telltale/internal/accessresources"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/reach"
)

var _ = Describe("a gateway in a cluster", func() {
	var w *world
	BeforeEach(func() { w = newWorld() })

	Describe("loading a credential", func() {
		It("asks nothing before the first request, and once for a hundred at a time", func() {
			w.start(policyOf("ai", 1, invoices), connection("billing", billingSpec))
			Eventually(w.reason("invoices")).Should(Equal("ready"))
			Expect(w.do("DELETE", "/invoices/v2/invoices", w.pass("invoices"), "").Code).To(Equal(http.StatusForbidden), "what is refused needs none")
			Expect(w.read()).To(BeZero())
			token := w.pass("invoices")
			var all sync.WaitGroup
			var good atomic.Int32
			for range 100 {
				all.Go(func() {
					if w.do("GET", "/invoices/v2/invoices", token, "").Code == http.StatusOK {
						good.Add(1)
					}
				})
			}
			all.Wait()
			Expect(good.Load()).To(Equal(int32(100)))
			Expect(w.read()).To(Equal(1))
			Expect(w.requests()[0]).To(Equal(asked{url: "https://billing.example.com/api/v2/invoices", authorization: "Bearer billing-key"}))
		})

		It("reads it again after the service refused it, and sends nothing twice", func() {
			w.start(policyOf("ai", 1, invoices), connection("billing", billingSpec))
			w.answer("billing.example.com", func(rw http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer changed-key" {
					rw.WriteHeader(http.StatusUnauthorized)
				}
			})
			secret, err := w.cluster.CoreV1().Secrets("ai").Get(context.Background(), "keys", metav1.GetOptions{})
			Expect(err).NotTo(HaveOccurred())
			first := w.get("invoices")
			Expect(first.Code).To(Equal(http.StatusBadGateway))
			Expect(first.Body.String()).To(ContainSubstring("refused the gateway's own credential"))
			Expect(w.requests()).To(HaveLen(1))
			secret.Data["billing"] = []byte("changed-key\n")
			_, err = w.cluster.CoreV1().Secrets("ai").Update(context.Background(), secret, metav1.UpdateOptions{})
			Expect(err).NotTo(HaveOccurred())
			Expect(w.get("invoices").Code).To(Equal(http.StatusBadGateway), "a new key is not read again for each request")
			w.later.Store(int64(10 * time.Second))
			Expect(w.get("invoices").Code).To(Equal(http.StatusBadGateway), "this one says that the key is refused")
			Expect(w.get("invoices").Code).To(Equal(http.StatusOK))
			Expect(w.requests()).To(HaveLen(4))
		})

		It("only hurts the roles of a source that is away, and says no secret", func() {
			w.start(policyOf("ai", 1, invoices, orders, claude), connection("billing", strings.Replace(billingSpec, "name: keys", "name: lost", 1)), connection("orders", ordersSpec), connection("writing", writingSpec))
			w.cluster.PrependReactor("get", "secrets", func(action kubetesting.Action) (bool, runtime.Object, error) {
				if action.(kubetesting.GetAction).GetName() == "lost" {
					return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "lost", fmt.Errorf("orders-key"))
				}
				return false, nil, nil
			})
			away := w.get("invoices")
			Expect(away.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(away.Body.String()).To(ContainSubstring("the source of the credential for this role is away, so nothing was sent"))
			Expect(w.get("orders").Code).To(Equal(http.StatusOK))
			Expect(w.do("POST", "/claude/v1/messages", w.pass("claude"), `{"model":"claude-opus-5-6"}`).Code).To(Equal(http.StatusOK))
			Expect(w.requests()).To(ConsistOf(asked{url: "http://orders.shop.svc:8080/list", authorization: "Bearer orders-key"}, asked{url: "https://api.anthropic.com/v1/messages", key: "writing-key", body: `{"model":"claude-opus-5-6"}`}))
			Expect(w.logged()).To(ContainSubstring("the credential of the connection billing: Kubernetes answered Forbidden"))
			for _, text := range []string{w.logged(), away.Body.String(), fmt.Sprint(w.serving())} {
				Expect(text).NotTo(Or(ContainSubstring("-key"), ContainSubstring("lost"), ContainSubstring("eyJ")))
			}
		})

		It("takes up another connection at once", func() {
			w.start(policyOf("ai", 1, invoices), connection("billing", billingSpec))
			Expect(w.get("invoices").Code).To(Equal(http.StatusOK))
			connections := w.resources.Resource(accessresources.Connections).Namespace("ai")
			_, err := connections.Update(context.Background(), connection("billing", strings.Replace(billingSpec, "key: billing", "key: orders", 1)), metav1.UpdateOptions{})
			Expect(err).NotTo(HaveOccurred())
			Eventually(func() string {
				w.get("invoices")
				got := w.requests()
				return got[len(got)-1].authorization
			}).Should(Equal("Bearer orders-key"))
		})

		It("asks an OAuth token endpoint, for as long as the token lasts", func() {
			w.start(policyOf("ai", 1, invoices), connection("billing", `http: {url: "https://billing.example.com/api", oauth: {clientID: {value: me}, clientSecret: {valueFrom: {secretKeyRef: {name: keys, key: billing}}}, tokenURL: "https://sign-in.example.com/token", params: {resource: billing}}}`))
			w.answer("sign-in.example.com", func(rw http.ResponseWriter, _ *http.Request) {
				rw.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(rw, `{"access_token":"minted-key","token_type":"Bearer","expires_in":3600}`)
			})
			for range 2 {
				Expect(w.get("invoices").Code).To(Equal(http.StatusOK))
			}
			got := w.requests()
			Expect(got).To(HaveLen(3))
			Expect(got[0].url).To(Equal("https://sign-in.example.com/token"))
			Expect(got[0].body).To(And(ContainSubstring("resource=billing"), ContainSubstring("grant_type=client_credentials")))
			Expect(got[2].authorization).To(Equal("Bearer minted-key"))
		})

		It("exchanges its own token at the broker, which it sends nowhere else", func() {
			token, err := w.signer.Sign(issuer.Token{Subject: "system:serviceaccount:ai:ai", Audience: broker, Until: time.Now().Add(time.Hour)})
			Expect(err).NotTo(HaveOccurred())
			// As Kubernetes projects one.
			Expect(os.MkdirAll(filepath.Join(w.tokens, "..data"), 0o700)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(w.tokens, "..data", "broker"), []byte(token), 0o600)).To(Succeed())
			Expect(os.Symlink("..data/broker", filepath.Join(w.tokens, "broker"))).To(Succeed())
			var form string
			w.answer("access.example.com", func(rw http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/token" {
					w.signer.ServeHTTP(rw, r)
					return
				}
				Expect(r.ParseForm()).To(Succeed())
				form = r.PostForm.Get("audience") + " " + r.PostForm.Get("subject_token")
				rw.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(rw, `{"access_token":"exchanged-key","token_type":"Bearer","expires_in":900}`)
			})
			w.start(policyOf("ai", 1, orders), connection("orders", exchange(filepath.Join(w.tokens, "broker"), broker)))
			Expect(w.get("orders").Code).To(Equal(http.StatusOK), w.logged())
			Expect(form).To(Equal("role:orders-api " + token))
			Expect(w.requests()).To(Equal([]asked{{url: "http://orders.shop.svc:8080/list", authorization: "Bearer exchanged-key"}}))
		})

		It("gives a private certificate authority and a client certificate to the client that verifies, and not to lookups", func() {
			w.start(policyOf("ai", 1, invoices), connection("billing", strings.TrimSuffix(billingSpec, "}")+`, tls: {ca: {value: "the-ca"}, cert: {value: "the-cert"}, key: {valueFrom: {secretKeyRef: {name: keys, key: orders}}}}}`))
			Expect(w.get("invoices").Code).To(Equal(http.StatusOK))
			w.mu.Lock()
			defer w.mu.Unlock()
			Expect(w.tls).To(ConsistOf(reach.TLS{}, reach.TLS{CA: "the-ca", Cert: "the-cert", Key: "orders-key"}))
		})
	})

	Describe("a plugin", func() {
		It("keeps the protocol, as the ones that a gateway has do", func(ctx SpecContext) {
			binaries := plugin.Discover(plugin.SearchPath{Dirs: w.settings["CONNECTION_PLUGINS_DIR"]})
			Expect(plugintest.Check(ctx, plugintest.Options{Binary: binaries[0], Secrets: []string{"vault-key"}})).To(Succeed())
		})

		picks := func(references string) { w.settings["CONNECTIONS"] = `[{"refs":[` + references + `]}]` }

		It("gives a whole connection, whose lease is released as the gateway stops", func() {
			picks(`"connection://acme/billing"`)
			server := w.start(policyOf("ai", 1, invoices)).server
			Eventually(w.reason("invoices")).Should(Equal("ready"))
			Expect(w.file("asked")).To(BeEmpty())
			for range 2 {
				Expect(w.get("invoices").Code).To(Equal(http.StatusOK), w.logged())
			}
			Expect(w.requests()[1].authorization).To(Equal("Bearer vault-key"))
			Expect(w.file("asked")).To(Equal([]string{"billing"}))
			Expect(w.serving()["connections"]).To(Equal([]any{map[string]any{"name": "billing", "type": "acme", "source": "plugin"}}))
			Expect(server.Close(context.Background())).To(Succeed())
			Expect(w.file("released")).To(Equal([]string{"lease-billing"}))
		})

		DescribeTable("that gives none", func(reference string, status int, told, logged string) {
			picks(`"connection://acme/` + reference + `"`)
			w.start(policyOf("ai", 1, strings.Replace(invoices, "credential: billing", "credential: "+reference, 1)))
			answer := w.get("invoices")
			Expect(answer.Code).To(Equal(status))
			Expect(answer.Body.String()).To(ContainSubstring(told))
			Expect(w.logged()).To(ContainSubstring(logged))
			Expect(w.logged() + answer.Body.String()).NotTo(ContainSubstring("vault-key"))
			Expect(w.requests()).To(BeEmpty())
		},
			Entry("because somebody has to approve it", "waits", 503, "approve the use of the credential for this role first, at https://vault.example.com/approve/1", "answered approval_required"),
			Entry("because it is refused", "denied", 502, "refuses it to the gateway", "answered denied"),
			Entry("because it is away", "gone", 503, "is away", "answered unavailable"),
			Entry("for this address", "elsewhere", 502, "is for another address", "is for https://other.example.com"),
		)

		It("has a credential for a Connection, which does not follow a reference in it", func() {
			from := func(name string) string {
				return `http: {url: "https://billing.example.com/api", bearer: {valueFrom: {connection: "connection://acme/` + name + `"}}}`
			}
			w.start(policyOf("ai", 1, invoices, strings.NewReplacer("name: invoices", "name: other", "credential: billing", "credential: other").Replace(invoices)), connection("billing", from("key")), connection("other", from("reads-a-secret")))
			Expect(w.get("invoices").Code).To(Equal(http.StatusOK), w.logged())
			Expect(w.requests()[0].authorization).To(Equal("Bearer vault-key"))
			Expect(w.do("GET", "/other/v2/invoices", w.pass("other"), "").Code).To(Equal(http.StatusServiceUnavailable))
			Expect(w.logged()).To(ContainSubstring("a reference to another secret, which is not followed"))
			Expect(w.read()).To(BeZero())
			Expect(w.serving()["connections"]).To(ContainElement(map[string]any{"name": "billing", "type": "http", "source": "connection"}))
		})

		It("is not run from anywhere but its directory", func() {
			GinkgoT().Setenv("PATH", w.settings["CONNECTION_PLUGINS_DIR"]+":"+os.Getenv("PATH"))
			w.settings["CONNECTION_PLUGINS_DIR"] = GinkgoT().TempDir()
			picks(`"connection://acme/billing"`)
			w.start(policyOf("ai", 1, invoices))
			Eventually(w.reason("invoices")).Should(Equal("the connection billing cannot be used: the gateway has no plugin for its reference"))
		})
	})

	It("sends the headers of a connection", func() {
		w.answer("billing.example.com", func(rw http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(rw, r.Header.Get("X-Billing-Key"))
		})
		w.start(policyOf("ai", 1, invoices), connection("billing", `http: {url: "https://billing.example.com/api", headers: [{name: X-Billing-Key, valueFrom: {secretKeyRef: {name: keys, key: billing}}}]}`))
		Expect(w.get("invoices").Body.String()).To(Equal("billing-key"), w.logged())
	})

	Describe("the selectors", func() {
		It("leave out a policy without freeing the names of its roles, and follow its labels", func() {
			w.settings["POLICIES"] = `[{"matchLabels":{"team":"newer"}},{"names":["third*"]}]`
			w.start(policyOf("older", 1, invoices), policyOf("newer", 2, orders), policyOf("third", 3, claude), policyOf("thief", 4, invoices),
				connection("billing", billingSpec), connection("orders", ordersSpec), connection("writing", writingSpec))
			Eventually(w.reason("orders")).Should(Equal("ready"))
			Expect(w.reason("claude")()).To(Equal("ready"))
			Expect(w.reason("invoices")()).To(Equal("none"))
			Expect(w.get("invoices").Code).To(Equal(http.StatusForbidden))

			thief := policyOf("thief", 4, invoices)
			thief.SetLabels(map[string]string{"team": "newer"})
			policies := w.resources.Resource(accessresources.AccessPolicies).Namespace("access")
			_, err := policies.Update(context.Background(), thief, metav1.UpdateOptions{})
			Expect(err).NotTo(HaveOccurred())
			Consistently(w.reason("invoices"), "300ms").Should(Equal("none"), "its name is the older policy's")

			second := policyOf("newer", 2, orders)
			second.SetLabels(nil)
			_, err = policies.Update(context.Background(), second, metav1.UpdateOptions{})
			Expect(err).NotTo(HaveOccurred())
			Eventually(w.reason("orders")).Should(Equal("none"))
			Expect(w.get("orders").Code).To(Equal(http.StatusForbidden))
		})

		It("leave out what the broker says it does not use, so that the same policy has a name at both", func() {
			refused := policyOf("older", 1, invoices)
			Expect(unstructured.SetNestedSlice(refused.Object, []any{map[string]any{"type": "Ready", "status": "False", "reason": "Refused", "observedGeneration": int64(1)}}, "status", "conditions")).To(Succeed())
			w.start(refused, policyOf("newer", 2, invoices), connection("billing", billingSpec))
			Eventually(w.reason("invoices")).Should(Equal("ready"))
			Expect(fmt.Sprint(w.serving()["roles"])).To(ContainSubstring("policy:newer"))
		})

		It("serve a role only by a connection that is selected, here and now", func() {
			elsewhere := connection("orders", ordersSpec)
			elsewhere.SetNamespace("other")
			w.start(policyOf("ai", 1, invoices, orders), connection("billing", billingSpec), elsewhere)
			Eventually(w.reason("invoices")).Should(Equal("ready"))
			Expect(w.reason("orders")()).To(Equal("the gateway selects no connection orders"))
			answer := w.get("orders")
			Expect(answer.Code).To(Equal(http.StatusServiceUnavailable))
			Expect(answer.Body.String()).To(ContainSubstring("the gateway selects no connection orders"))

			unlabelled := connection("billing", billingSpec)
			unlabelled.SetLabels(nil)
			_, err := w.resources.Resource(accessresources.Connections).Namespace("ai").Update(context.Background(), unlabelled, metav1.UpdateOptions{})
			Expect(err).NotTo(HaveOccurred())
			Eventually(w.reason("invoices")).Should(Equal("the gateway selects no connection billing"))
			Expect(w.get("invoices").Code).To(Equal(http.StatusServiceUnavailable))
			Expect(w.requests()).To(BeEmpty())
		})

		It("refuse a name that a resource and a reference both have", func() {
			w.settings["CONNECTIONS"] = `[{"all":true},{"refs":["connection://acme/billing"]}]`
			w.start(policyOf("ai", 1, invoices), connection("billing", billingSpec))
			Eventually(w.reason("invoices")).Should(ContainSubstring("two of the selected connections have this name"))
		})

		DescribeTable("that do not hold keep it from starting", func(name, value, why string) {
			w.settings[name] = value
			_, err := accessgateway.New(w.options())
			Expect(err).To(MatchError(ContainSubstring(why)))
		},
			Entry("none", "CONNECTIONS", "", "CONNECTIONS is not set"),
			Entry("an empty one", "CONNECTIONS", `[{}]`, "CONNECTIONS[0]"),
			Entry("a misspelled one", "CONNECTIONS", `[{"matchLabel":{"a":"b"}}]`, "matchLabel"),
			Entry("no policy at all", "POLICIES", `[]`, "picks nothing"),
			Entry("a misspelled one of policies", "POLICIES", `[{"types":["http"]}]`, "types"),
			Entry("the namespace of its broker", "NAMESPACE", "access", "NAMESPACE and POLICIES_NAMESPACE are both access"),
			Entry("an address that no pass is for", "GATEWAY", "http://gateway.example.com", "GATEWAY"),
		)
	})

	Describe("a connection", func() {
		DescribeTable("is not used", func(role, name, spec, why string) {
			w.start(policyOf("ai", 1, role), connection(name, strings.ReplaceAll(spec, "TOKENS", w.tokens)))
			at := strings.SplitN(strings.TrimPrefix(role, "{name: "), ",", 2)[0]
			Eventually(w.reason(at)).Should(ContainSubstring(why))
			Expect(fmt.Sprint(w.serving()) + w.logged()).NotTo(Or(ContainSubstring("hunter2"), ContainSubstring("keys")))
			Expect(w.do("GET", "/"+at+"/v2/x", w.pass(at), "").Code).To(Equal(http.StatusServiceUnavailable))
			Expect(w.requests()).To(BeEmpty())
			Expect(w.read()).To(BeZero())
		},
			Entry("with a literal token", invoices, "billing", `http: {url: "https://billing.example.com/api", bearer: {value: hunter2}}`, "bearer: a literal value would be stored"),
			Entry("with a literal key", claude, "writing", `anthropic: {apiKey: {value: hunter2}}`, "password: a literal value"),
			Entry("with a literal token among its properties", invoices, "billing", `type: http, url: {value: "https://billing.example.com/api"}, properties: {bearer: hunter2}`, "bearer: a literal value"),
			Entry("with a token in its address", invoices, "billing", `http: {url: "https://me:hunter2@billing.example.com/api"}`, "its url"),
			Entry("without a check of certificates", invoices, "billing", strings.TrimSuffix(billingSpec, "}")+", insecureTLS: true}", "skips the check of the service's certificate"),
			Entry("without a check of certificates in tls", invoices, "billing", strings.TrimSuffix(billingSpec, "}")+", tls: {insecureSkipVerify: true}}", "skips the check of the service's certificate"),
			Entry("with a cluster of its own to read from", invoices, "billing", billingSpec+`, properties: {kubeconfig: /etc/kube}`, "has the property kubeconfig"),
			Entry("with a field that there is not", invoices, "billing", strings.TrimSuffix(billingSpec, "}")+", bearr: {value: x}}", "unknown field"),
			Entry("for another host", strings.Replace(invoices, "billing.example.com", "other.example.com", 1), "billing", billingSpec, "is for https://billing.example.com/api, and not for https://other.example.com/api"),
			Entry("for another port", strings.Replace(invoices, "billing.example.com", "billing.example.com:8443", 1), "billing", billingSpec, "and not for"),
			Entry("for a path beside", strings.Replace(invoices, "com/api", "com/apis", 1), "billing", billingSpec, "and not for"),
			Entry("for a path that leads out", strings.Replace(invoices, "com/api", "com/api/../x", 1), "billing", billingSpec, "read in two ways"),
			Entry("of a type that says another address", claude, "writing", `openai: {apiKey: {valueFrom: {secretKeyRef: {name: keys, key: writing}}}}`, "is for https://api.openai.com"),
			Entry("of a type that cannot be authenticated", invoices, "billing", `aws: {url: {value: "https://billing.example.com/api"}, accessKey: {valueFrom: {secretKeyRef: {name: keys, key: a}}}, secretKey: {valueFrom: {secretKeyRef: {name: keys, key: b}}}}`, "cannot authenticate a connection of type aws"),
			Entry("of a GitHub App, for whose tokens commons-db has a client of its own", invoices, "billing", `github: {app: {id: 1, installationID: 2, privateKey: {valueFrom: {secretKeyRef: {name: keys, key: a}}}}}`, "has the property"),
			Entry("with a token of a service account", invoices, "billing", `http: {url: "https://billing.example.com/api", bearer: {valueFrom: {serviceAccount: default}}}`, "alone"),
			Entry("with the pod's token for the API server", orders, "orders", exchange("/var/run/secrets/kubernetes.io/serviceaccount/token", broker), "its tokenFile is not in"),
			Entry("with a token file that leads out", orders, "orders", exchange("TOKENS/../token", broker), "its tokenFile is not in"),
			Entry("that sends the gateway's token to somebody else", orders, "orders", exchange("TOKENS/broker", "https://access.example.com.evil.example"), "exchanged nowhere else"),
		)

		It("of another connection's reference is no way into another namespace", func() {
			w.start(policyOf("ai", 1, invoices), connection("billing", `http: {url: "https://billing.example.com/api", bearer: {valueFrom: {connection: "connection://other/key"}}}`))
			Eventually(w.reason("invoices")).Should(ContainSubstring("no plugin of the gateway has"))
		})

		It("is needed for a service of the cluster, also where that needs no credential", func() {
			tools := `{name: tools, mcp: {url: "https://tools.shop.svc:8443/mcp", tools: [search]}, approval: self, maxDuration: 1h, access: [remote-proxy]}`
			call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search","arguments":{}}}`
			w.start(policyOf("ai", 1, tools), connection("orders", ordersSpec))
			Eventually(w.reason("tools")).Should(ContainSubstring("selects no connection with its address"))
			Expect(w.do("POST", "/tools/mcp", w.pass("tools"), call).Code).To(Equal(http.StatusServiceUnavailable))
			_, err := w.resources.Resource(accessresources.Connections).Namespace("ai").Create(context.Background(), connection("tools", `http: {url: "https://tools.shop.svc:8443", bearer: {valueFrom: {secretKeyRef: {name: keys, key: orders}}}, tls: {ca: {value: the-ca}}}`), metav1.CreateOptions{})
			Expect(err).NotTo(HaveOccurred())
			Eventually(w.reason("tools")).Should(Equal("ready"))
			w.answer("tools.shop.svc", func(rw http.ResponseWriter, _ *http.Request) {
				rw.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(rw, `{"jsonrpc":"2.0","id":1,"result":{}}`)
			})
			Expect(w.do("POST", "/tools/mcp", w.pass("tools"), call).Body.String()).To(ContainSubstring("result"), w.logged())
			Expect(w.requests()).To(Equal([]asked{{url: "https://tools.shop.svc:8443/mcp", body: w.requests()[0].body}}), "without the credential")
			Expect(w.tls).To(ContainElement(reach.TLS{CA: "the-ca"}))
		})
	})

	Describe("a token", func() {
		It("is for this gateway alone, and for the rules that both have", func() {
			w.start(policyOf("ai", 1, invoices), connection("billing", billingSpec))
			Expect(w.do("GET", "/invoices/v2/invoices", w.passFor("https://other.example.com", "invoices"), "").Code).To(Equal(http.StatusUnauthorized))
			before := w.pass("invoices")
			changed := policyOf("ai", 1, invoices)
			Expect(unstructured.SetNestedField(changed.Object, `@id("closed") forbid (principal, action == Action::"http:POST", resource);`, "spec", "policy")).To(Succeed())
			_, err := w.resources.Resource(accessresources.AccessPolicies).Namespace("access").Update(context.Background(), changed, metav1.UpdateOptions{})
			Expect(err).NotTo(HaveOccurred())
			Eventually(func() string { return w.do("GET", "/invoices/v2/invoices", before, "").Body.String() }).Should(ContainSubstring("rules_changed"))
			w.policies = []*unstructured.Unstructured{changed}
			Expect(w.get("invoices").Code).To(Equal(http.StatusOK))
		})
	})

	It("is ready without its broker, and says what it serves to whoever reads its resource", func() {
		w.answer("access.example.com", func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusBadGateway) })
		w.start(policyOf("ai", 1, invoices, orders), connection("orders", ordersSpec), connection("billing", billingSpec))
		Expect(w.get("orders").Code).To(Equal(http.StatusServiceUnavailable))
		Expect(w.do("GET", "/health", "", "").Code).To(Equal(http.StatusOK))
		Eventually(w.serving).Should(Equal(map[string]any{
			"observedGeneration": int64(3),
			"roles":              []any{map[string]any{"name": "invoices", "policy": "ai", "ready": true, "reason": ""}, map[string]any{"name": "orders", "policy": "ai", "ready": true, "reason": ""}},
			"connections":        []any{map[string]any{"name": "billing", "type": "http", "source": "secret"}, map[string]any{"name": "orders", "type": "http", "source": "secret"}},
		}))
		object, err := w.resources.Resource(accessgateway.AccessGateways).Namespace("ai").Get(context.Background(), "ai", metav1.GetOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(object.Object["status"]).To(HaveKey("conditions"), "the operator's part stays")
		for _, action := range w.resources.Actions() {
			if action.GetVerb() != "list" && action.GetVerb() != "watch" {
				Expect(action.GetResource()).To(Equal(accessgateway.AccessGateways))
			}
		}
	})

	Describe("as a server", func() {
		// upstream has w reach a server of this machine, whose answer is a stream.
		upstream := func(handler http.HandlerFunc) {
			server := httptest.NewServer(handler)
			DeferCleanup(server.Close)
			inner := w.client
			w.client = func(settings reach.TLS) (http.RoundTripper, error) {
				rest, err := inner(settings)
				return through(func(r *http.Request) (*http.Response, error) {
					if r.URL.Hostname() != "orders.shop.svc" {
						return rest.RoundTrip(r)
					}
					r = r.Clone(r.Context())
					r.URL.Host = server.Listener.Addr().String()
					return http.DefaultTransport.RoundTrip(r)
				}), err
			}
		}
		serve := func(limits accessgateway.Limits) (string, context.CancelFunc, chan error) {
			objects := []*unstructured.Unstructured{policyOf("ai", 1, orders), connection("orders", ordersSpec)}
			w.policies = objects[:1]
			server, err := accessgateway.New(w.options(objects...))
			Expect(err).NotTo(HaveOccurred())
			w.server = server
			listener := listen()
			ctx, stop := context.WithCancel(context.Background())
			DeferCleanup(stop)
			ended := make(chan error, 1)
			go func() { ended <- server.Serve(ctx, listener, limits) }()
			at := "http://" + listener.Addr().String()
			Eventually(func() int {
				answer, err := http.Get(at + "/health")
				if err != nil {
					return 0
				}
				_ = answer.Body.Close()
				return answer.StatusCode
			}).Should(Equal(200))
			return at, stop, ended
		}
		open := func(at string) *http.Response {
			r, err := http.NewRequest("GET", at+"/orders/list", nil)
			Expect(err).NotTo(HaveOccurred())
			r.Header.Set("Authorization", "Bearer "+w.pass("orders"))
			answer, err := http.DefaultClient.Do(r)
			Expect(err).NotTo(HaveOccurred())
			Expect(answer.StatusCode).To(Equal(200), w.logged())
			DeferCleanup(answer.Body.Close)
			return answer
		}

		It("lets a stream go on for longer than any of its limits, also while it stops", func(SpecContext) {
			next := make(chan struct{})
			upstream(func(rw http.ResponseWriter, _ *http.Request) {
				for i := range 3 {
					_, _ = fmt.Fprintf(rw, "%d\n", i)
					rw.(http.Flusher).Flush()
					<-next
				}
			})
			short := 100 * time.Millisecond
			at, stop, ended := serve(accessgateway.Limits{Header: short, Idle: short, Grace: 10 * time.Second})
			lines := bufio.NewReader(open(at).Body)
			Expect(lines.ReadString('\n')).To(Equal("0\n"))
			time.Sleep(4 * short)
			next <- struct{}{}
			Expect(lines.ReadString('\n')).To(Equal("1\n"))
			stop()
			Consistently(ended, short).ShouldNot(Receive())
			Expect(w.do("GET", "/health", "", "").Code).To(Equal(http.StatusServiceUnavailable))
			_, err := net.Dial("tcp", strings.TrimPrefix(at, "http://"))
			Expect(err).To(HaveOccurred(), "new connections are refused")
			next <- struct{}{}
			Expect(lines.ReadString('\n')).To(Equal("2\n"))
			next <- struct{}{}
			Eventually(ended).Should(Receive(BeNil()))
		}, SpecTimeout(20*time.Second))

		It("ends a stream that goes on for longer than it may", func(SpecContext) {
			upstream(func(rw http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(rw, "0\n")
				rw.(http.Flusher).Flush()
				<-r.Context().Done()
			})
			at, stop, ended := serve(accessgateway.Limits{Header: time.Second, Idle: time.Second, Grace: 200 * time.Millisecond})
			lines := bufio.NewReader(open(at).Body)
			Expect(lines.ReadString('\n')).To(Equal("0\n"))
			stop()
			Eventually(ended, 5*time.Second).Should(Receive(BeNil()))
			_, err := lines.ReadString('\n')
			Expect(err).To(HaveOccurred())
		}, SpecTimeout(20*time.Second))
	})

	It("reads a ConfigMap too, for what is no secret to its cluster", func() {
		_, err := w.cluster.CoreV1().ConfigMaps("ai").Create(context.Background(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "shared", Namespace: "ai"}, Data: map[string]string{"token": "shared-key"}}, metav1.CreateOptions{})
		Expect(err).NotTo(HaveOccurred())
		w.start(policyOf("ai", 1, orders), connection("orders", `http: {url: "http://orders.shop.svc:8080", bearer: {valueFrom: {configMapKeyRef: {name: shared, key: token}}}}`))
		Expect(w.get("orders").Code).To(Equal(http.StatusOK), w.logged())
		Expect(w.requests()[0].authorization).To(Equal("Bearer shared-key"))
	})
})

type through func(*http.Request) (*http.Response, error)

func (t through) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func exchange(file, issuer string) string {
	return `http: {url: "http://orders.shop.svc:8080", bearer: {valueFrom: {oidc: {identity: {serviceAccount: {tokenFile: "` + file + `"}}, exchange: {issuer: "` + issuer + `", audience: "role:orders-api"}}}}}`
}
