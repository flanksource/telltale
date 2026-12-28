package accessoperator_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/flanksource/telltale/internal/accessoperator"
	"github.com/flanksource/telltale/internal/vaultconnection"
)

// aGateway is that of the examples by another name, for a broker in the usual namespace.
func aGateway(in, name, broker string) *unstructured.Unstructured {
	GinkgoHelper()
	made := documents("gateway.yaml")[0]
	made.SetNamespace(in)
	made.SetName(name)
	set(made, "brokerRef", map[string]any{"name": broker, "namespace": namespace})
	return made
}

// atCloudflare has a gateway published in place of run in pods.
func atCloudflare(spec map[string]any) {
	delete(spec, "kubernetes")
	spec["cloudflare"] = map[string]any{"accountId": "acme", "zone": "example.com", "connectionRef": map[string]any{"name": "cloudflare-api"}, "secretStore": "telltale"}
}

func gatewayObject(in, name string) *unstructured.Unstructured {
	made := &unstructured.Unstructured{}
	made.SetAPIVersion("telltale.flanksource.com/v1alpha1")
	made.SetKind(accessoperator.GatewayKind)
	made.SetNamespace(in)
	made.SetName(name)
	return made
}

func settingsOf(pod corev1.PodSpec) map[string]string {
	settings := map[string]string{}
	for _, one := range pod.Containers[0].Env {
		// As Kubernetes reads them.
		settings[one.Name] = strings.ReplaceAll(one.Value, "$$", "$")
	}
	return settings
}

var _ = Describe("an AccessGateway", func() {
	DescribeTable("names the field that is wrong", func(change func(spec map[string]any), wanted ...string) {
		object := aGateway(elsewhere, "ai", "telltale-access")
		change(object.Object["spec"].(map[string]any))
		var gateway accessoperator.AccessGateway
		Expect(runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(object.Object, &gateway, true)).To(Succeed())
		err := gateway.Validate()
		if len(wanted) == 0 {
			Expect(err).NotTo(HaveOccurred())
			return
		}
		for _, one := range wanted {
			Expect(err).To(MatchError(ContainSubstring(one)))
		}
	},
		Entry("nothing in the example", func(map[string]any) {}),
		Entry("nothing in a hub on a tailnet", func(s map[string]any) { s["vault"] = map[string]any{"hub": "http://telltale-offline"} }),
		Entry("the address", func(s map[string]any) { s["address"] = "http://ai.example.com" }, "spec.address"),
		Entry("a port with a route", func(s map[string]any) { s["address"] = "https://ai.example.com:8443" }, "spec.address"),
		Entry("nothing at Cloudflare", atCloudflare),
		Entry("two platforms", func(s map[string]any) {
			pods := s["kubernetes"]
			atCloudflare(s)
			s["kubernetes"] = pods
		}, "exactly one of [spec.kubernetes spec.cloudflare]"),
		Entry("what Cloudflare needs", func(s map[string]any) {
			s["address"] = "https://ai.example.org:8443"
			atCloudflare(s)
			s["cloudflare"] = map[string]any{"accountId": "", "zone": "example.com", "connectionRef": map[string]any{"name": ""}, "secretStore": "", "worker": "Not_a-name"}
		}, "spec.address", "is not in spec.cloudflare.zone", "spec.cloudflare.accountId", "spec.cloudflare.connectionRef.name", "spec.cloudflare.secretStore", "spec.cloudflare.worker"),
		Entry("no platform", func(s map[string]any) { delete(s, "kubernetes") }, "spec.kubernetes"),
		Entry("no pods", func(s map[string]any) { s["kubernetes"] = map[string]any{"replicas": int64(0)} }, "spec.kubernetes.replicas"),
		Entry("no broker", func(s map[string]any) { s["brokerRef"] = map[string]any{"name": ""} }, "spec.brokerRef.name", "spec.brokerRef.namespace"),
		Entry("a broker beside it", func(s map[string]any) { s["brokerRef"] = map[string]any{"name": "a", "namespace": elsewhere} }, "spec.brokerRef.namespace", "a namespace of its own"),
		Entry("policies that pick nothing", func(s map[string]any) { s["policies"] = []any{} }, "spec.policies"),
		Entry("selectors", func(s map[string]any) {
			s["policies"] = []any{map[string]any{"all": true}, map[string]any{}}
			s["connections"] = []any{map[string]any{"refs": []any{"billing"}}}
		}, "spec.policies[1]", "spec.connections[0]"),
		Entry("no connections", func(s map[string]any) { s["connections"] = []any{} }, "spec.connections"),
		Entry("the vault", func(s map[string]any) {
			s["vault"] = map[string]any{"hub": "https://hub.example.com", "tokens": map[string]any{"a/b": map[string]any{"secret": ""}}, "caConfigMap": map[string]any{"name": "ca", "key": ""}}
		}, "spec.vault.role", "spec.vault.tokens", "spec.vault.caConfigMap"),
		Entry("a token over plain HTTP", func(s map[string]any) {
			s["vault"] = map[string]any{"hub": "http://hub", "role": "hub-reader"}
		}, "spec.vault.hub"),
	)
})

// gatewaySpecs share the API server of the others.
func gatewaySpecs(w *operating) {
	get := func(in, name string, object client.Object) error {
		return w.admin.Get(w.ctx, client.ObjectKey{Namespace: in, Name: name}, object)
	}
	ready := func(in, name string) func() string {
		return func() string {
			gateway := gatewayObject(in, name)
			if err := get(in, name, gateway); err != nil {
				return err.Error()
			}
			conditions, _, _ := unstructured.NestedSlice(gateway.Object, "status", "conditions")
			if len(conditions) != 1 {
				return "no status"
			}
			one := conditions[0].(map[string]any)
			return fmt.Sprint(one["status"], " ", one["reason"], " ", one["message"])
		}
	}
	// change has a resource changed, as often as it takes.
	change := func(object client.Object, how func()) {
		GinkgoHelper()
		Eventually(func() error {
			if err := w.admin.Get(w.ctx, client.ObjectKeyFromObject(object), object); err != nil {
				return err
			}
			how()
			return w.admin.Update(w.ctx, object)
		}, patience).Should(Succeed())
	}
	create := func(objects ...client.Object) {
		GinkgoHelper()
		for _, one := range objects {
			Expect(w.admin.Create(w.ctx, one)).To(Succeed())
		}
	}
	started := func(gateway *unstructured.Unstructured) {
		GinkgoHelper()
		create(gateway)
		Eventually(ready(gateway.GetNamespace(), gateway.GetName()), patience).Should(Equal("False Starting The gateway is starting"))
	}
	// may is whether the pods of a gateway may do something.
	may := func(in, name, verb, where, resource string) bool {
		GinkgoHelper()
		return w.may(in, name+"-access-gateway", verb, where, resource)
	}
	readsPolicies := func(in, name string) func() bool {
		return func() bool {
			return may(in, name, "watch", namespace, "telltale.flanksource.com/accesspolicies")
		}
	}
	replicas := func(in, name string) func() int32 {
		return func() int32 {
			var deployment appsv1.Deployment
			Expect(get(in, name+"-access-gateway", &deployment)).To(Succeed())
			return *deployment.Spec.Replicas
		}
	}

	It("makes a gateway with the settings of the contract, and says when it runs", func() {
		broker, gateway := example("wanted"), aGateway(elsewhere, "ai", "wanted")
		Expect(unstructured.SetNestedField(gateway.Object, map[string]any{"cloud": "me"}, "spec", "kubernetes", "serviceAccount", "annotations")).To(Succeed())
		Expect(unstructured.SetNestedField(gateway.Object, map[string]any{"name": "authorities", "key": "bundle"}, "spec", "vault", "caConfigMap")).To(Succeed())
		create(broker)
		started(gateway)

		var deployment appsv1.Deployment
		Expect(get(elsewhere, "ai-access-gateway", &deployment)).To(Succeed())
		pod := deployment.Spec.Template.Spec
		settings := settingsOf(pod)
		Expect(settings).To(Equal(map[string]string{
			"GATEWAY": "https://ai.example.com", "BROKER": "https://access.example.com", "POLICIES_NAMESPACE": namespace,
			"POLICIES": `[{"matchLabels":{"team":"ai"}}]`, "CONNECTIONS": `[{"matchLabels":{"gateway":"ai"}}]`,
			"NAMESPACE": elsewhere, "NAME": "ai", "CONNECTION_PLUGINS_DIR": "/usr/local/lib/telltale/plugins",
			"TELLTALE_VAULT_HUB": "https://hub.example.com", "TELLTALE_VAULT_ROLE": "hub-reader", "TELLTALE_VAULT_BROKER": "https://access.example.com",
			"TELLTALE_VAULT_TOKEN_FILE": "/var/run/secrets/telltale/broker", "TELLTALE_VAULT_CA": "/etc/telltale/vault-ca/ca.crt",
			"TELLTALE_VAULT_TOKENS": `{"deploy-token":{"secret":"acme/github","input":{"repository":"deploy"}}}`,
		}))
		delete(settings, "TELLTALE_VAULT_CA")
		_, err := vaultconnection.FromEnv(func(name string) string { return settings[name] })
		Expect(err).NotTo(HaveOccurred(), "the plugin takes them")

		Expect(pod.Containers[0].Args).To(Equal([]string{"access", "gateway", "serve"}))
		Expect(pod.Containers[0].ReadinessProbe.HTTPGet.Path).To(Equal("/health"))
		Expect(*pod.Containers[0].SecurityContext.ReadOnlyRootFilesystem).To(BeTrue())
		Expect(*deployment.Spec.Replicas).To(Equal(int32(2)))
		Expect(deployment.Spec.Strategy.RollingUpdate.MaxUnavailable.IntValue()).To(Equal(0))
		Expect(pod.Volumes).To(HaveLen(2), "none that lasts")
		token := pod.Volumes[0].Projected.Sources
		Expect(token).To(HaveLen(1))
		Expect(token[0].ServiceAccountToken.Audience).To(Equal("https://access.example.com"))
		Expect(pod.Volumes[1].ConfigMap.Items).To(Equal([]corev1.KeyToPath{{Key: "bundle", Path: "ca.crt"}}))
		// Its namespace has the restricted pod security, which the API server asks for here.
		create(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "as-made", Namespace: elsewhere}, Spec: pod})

		var account corev1.ServiceAccount
		Expect(get(elsewhere, "ai-access-gateway", &account)).To(Succeed())
		Expect(account.Annotations).To(HaveKeyWithValue("cloud", "me"))
		var service corev1.Service
		Expect(get(elsewhere, "ai-access-gateway", &service)).To(Succeed())
		var disruptions policyv1.PodDisruptionBudget
		Expect(get(elsewhere, "ai-access-gateway", &disruptions)).To(Succeed())
		var binding rbacv1.RoleBinding
		Expect(get(elsewhere, "ai-access-gateway-connections", &binding)).To(Succeed())
		listener, route := ofGatewayAPI("Gateway"), ofGatewayAPI("HTTPRoute")
		Expect(get(elsewhere, "ai-access-gateway", listener)).To(Succeed())
		Expect(get(elsewhere, "ai-access-gateway", route)).To(Succeed())
		rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "rules")
		Expect(rules[0]).To(HaveKeyWithValue("timeouts", map[string]any{"request": "0s"}), "a stream has no end")
		for _, owned := range []client.Object{&deployment, &account, &service, &disruptions, &binding, listener, route} {
			Expect(metav1.IsControlledBy(owned, gateway)).To(BeTrue(), "it goes with the resource")
		}
		var policies rbacv1.RoleBinding
		Expect(get(namespace, "ai-gateway-ai-access-gateway", &policies)).To(Succeed())
		Expect(policies.OwnerReferences).To(BeEmpty())

		deployment.Status = appsv1.DeploymentStatus{ObservedGeneration: deployment.Generation, Replicas: 2, UpdatedReplicas: 2, ReadyReplicas: 2, AvailableReplicas: 2}
		Expect(w.admin.Status().Update(w.ctx, &deployment)).To(Succeed())
		Eventually(ready(elsewhere, "ai"), patience).Should(Equal("True Running The gateway is running"))
	})

	It("gives the pods the two roles and nothing else", func() {
		var bindings rbacv1.RoleBindingList
		Expect(w.admin.List(w.ctx, &bindings)).To(Succeed())
		given := map[string]string{}
		for _, one := range bindings.Items {
			if slices.ContainsFunc(one.Subjects, func(s rbacv1.Subject) bool { return s.Name == "ai-access-gateway" && s.Namespace == elsewhere }) {
				given[one.Namespace] = one.RoleRef.Kind + "/" + one.RoleRef.Name
			}
		}
		Expect(given).To(Equal(map[string]string{elsewhere: "ClusterRole/telltale-access-gateway", namespace: "ClusterRole/telltale-access-gateway-policies"}))

		type right struct{ verb, where, resource string }
		allowed := map[right]bool{}
		for _, one := range []right{
			{"get", elsewhere, "/secrets"}, {"list", elsewhere, "/secrets"}, {"watch", elsewhere, "/secrets"}, {"create", elsewhere, "/serviceaccounts/token"},
			{"list", elsewhere, "mission-control.flanksource.com/connections"}, {"update", elsewhere, "mission-control.flanksource.com/connections"},
			{"patch", elsewhere, "telltale.flanksource.com/accessgateways/status"}, {"patch", elsewhere, "telltale.flanksource.com/accessgateways"},
			{"create", elsewhere, "/pods"}, {"get", elsewhere, "telltale.flanksource.com/accesspolicies"},
			{"list", namespace, "telltale.flanksource.com/accesspolicies"}, {"update", namespace, "telltale.flanksource.com/accesspolicies/status"},
			{"get", namespace, "/secrets"}, {"get", namespace, "/configmaps"}, {"get", namespace, "telltale.flanksource.com/vaultpolicies"},
			{"create", namespace, "/serviceaccounts/token"}, {"get", "default", "/secrets"}, {"get", "default", "telltale.flanksource.com/accesspolicies"},
		} {
			if may(elsewhere, "ai", one.verb, one.where, one.resource) {
				allowed[one] = true
			}
		}
		Expect(allowed).To(Equal(map[right]bool{
			{"get", elsewhere, "/secrets"}:                                         true,
			{"list", elsewhere, "mission-control.flanksource.com/connections"}:     true,
			{"patch", elsewhere, "telltale.flanksource.com/accessgateways/status"}: true,
			{"list", namespace, "telltale.flanksource.com/accesspolicies"}:         true,
		}))
	})

	It("runs two gateways of one broker in one namespace, each with rights of its own", func() {
		create(example("shared"))
		one, two := aGateway(elsewhere, "one", "shared"), aGateway(elsewhere, "two", "shared")
		started(one)
		started(two)
		Expect(readsPolicies(elsewhere, "two")()).To(BeTrue())
		Expect(w.admin.Delete(w.ctx, one)).To(Succeed())
		Eventually(readsPolicies(elsewhere, "one"), patience).Should(BeFalse())
		Consistently(readsPolicies(elsewhere, "two"), time.Second).Should(BeTrue())
	})

	It("gives nothing to who copies the address in another namespace, before and after the real gateway", func() {
		create(example("copied"))
		copied := aGateway(third, "real", "copied")
		create(copied)
		refused := And(HavePrefix("False Refused"), ContainSubstring("spec.accessGatewayNamespace"), Not(ContainSubstring(elsewhere)))
		nothing := func() {
			GinkgoHelper()
			Expect(readsPolicies(third, "real")()).To(BeFalse())
			Expect(apierrors.IsNotFound(get(namespace, third+"-real-access-gateway", &rbacv1.RoleBinding{}))).To(BeTrue())
			Expect(apierrors.IsNotFound(get(third, "real-access-gateway", &corev1.ServiceAccount{}))).To(BeTrue())
		}
		Eventually(ready(third, "real"), patience).Should(refused)
		nothing()

		started(aGateway(elsewhere, "real", "copied"))
		change(copied, func() { set(copied, "connections", []any{map[string]any{"all": true}}) })
		Eventually(func() int64 {
			Expect(get(third, "real", copied)).To(Succeed())
			conditions, _, _ := unstructured.NestedSlice(copied.Object, "status", "conditions")
			return conditions[0].(map[string]any)["observedGeneration"].(int64)
		}, patience).Should(Equal(int64(2)), "it was looked at again")
		Expect(ready(third, "real")()).To(refused)
		nothing()
		Expect(readsPolicies(elsewhere, "real")()).To(BeTrue())
		Expect(w.admin.Delete(w.ctx, copied)).To(Succeed())
	})

	It("refuses a gateway that could read the Secrets of a broker, also of another one", func() {
		beside := aGateway(namespace, "beside", "same")
		create(example("same"), beside)
		Eventually(ready(namespace, "beside"), patience).Should(And(HavePrefix("False Refused spec.brokerRef.namespace"), ContainSubstring("give it a namespace of its own")))
		Expect(apierrors.IsNotFound(get(namespace, "beside-access-gateway", &corev1.ServiceAccount{}))).To(BeTrue())

		welcoming, late := example("welcoming"), example("late")
		set(welcoming, "accessGatewayNamespace", third)
		late.SetNamespace(third)
		gateway := aGateway(third, "first", "welcoming")
		create(welcoming)
		started(gateway)
		readsSecrets := func() bool { return may(third, "first", "get", third, "/secrets") }
		Expect(readsSecrets()).To(BeTrue())
		create(late)
		Eventually(ready(third, "first"), patience).Should(And(HavePrefix("False Refused metadata.namespace"), ContainSubstring("give it a namespace of its own")))
		Expect(replicas(third, "first")()).To(BeZero())
		Expect(readsPolicies(third, "first")()).To(BeFalse())
		Expect(readsSecrets()).To(BeFalse(), "its pods that still end must not read SIGNING_KEY")

		Expect(w.admin.Delete(w.ctx, late)).To(Succeed())
		Eventually(readsPolicies(third, "first"), patience).Should(BeTrue())
		Eventually(replicas(third, "first"), patience).Should(Equal(int32(2)))
		Expect(w.admin.Delete(w.ctx, gateway)).To(Succeed())
	})

	It("refuses a gateway that its broker does not accept, and makes nothing of it", func() {
		create(example("strict"))
		other := aGateway(elsewhere, "uninvited", "strict")
		set(other, "address", "https://other.example.com")
		create(other, aGateway(elsewhere, "orphan", "nobody"))
		away := aGateway(elsewhere, "away", "strict")
		set(away, "brokerRef", map[string]any{"name": "strict", "namespace": "default"})
		create(away)
		Eventually(ready(elsewhere, "uninvited"), patience).Should(And(HavePrefix("False Refused spec.address"), Not(ContainSubstring("https://ai.example.com"))))
		Eventually(ready(elsewhere, "orphan"), patience).Should(Equal("False Refused spec.brokerRef: there is no AccessBroker nobody in telltale-access"))
		Eventually(ready(elsewhere, "away"), patience).Should(HavePrefix("False Refused spec.brokerRef.namespace"))
		for _, name := range []string{"uninvited", "orphan", "away"} {
			Expect(apierrors.IsNotFound(get(elsewhere, name+"-access-gateway", &corev1.ServiceAccount{}))).To(BeTrue(), name)
			Expect(readsPolicies(elsewhere, name)()).To(BeFalse(), name)
			// Nothing holds it back.
			Expect(w.admin.Delete(w.ctx, gatewayObject(elsewhere, name))).To(Succeed())
			Expect(apierrors.IsNotFound(get(elsewhere, name, gatewayObject(elsewhere, name)))).To(BeTrue(), name)
		}
	})

	It("stops a gateway whose broker withdraws its consent, and brings it back", func() {
		broker, gateway := example("fickle"), aGateway(elsewhere, "left", "fickle")
		create(broker)
		started(gateway)
		change(gateway, func() { set(gateway, "connections", []any{map[string]any{}}) })
		Eventually(ready(elsewhere, "left"), patience).Should(HavePrefix("False Refused spec.connections[0]"))
		Expect(replicas(elsewhere, "left")()).To(Equal(int32(2)), "a mistake alone does not stop it")
		Expect(readsPolicies(elsewhere, "left")()).To(BeTrue())

		change(broker, func() { set(broker, "accessGateway", "https://new.example.com") })
		Eventually(readsPolicies(elsewhere, "left"), patience).Should(BeFalse())
		Eventually(replicas(elsewhere, "left"), patience).Should(BeZero(), "nor does a mistake keep it")
		Eventually(ready(elsewhere, "left"), patience).Should(HavePrefix("False Refused spec.address"))

		change(gateway, func() { set(gateway, "connections", []any{map[string]any{"all": true}}) })
		change(broker, func() {
			set(broker, "accessGateway", "https://ai.example.com")
			set(broker, "address", "https://moved.example.com")
		})
		Eventually(readsPolicies(elsewhere, "left"), patience).Should(BeTrue())
		Eventually(replicas(elsewhere, "left"), patience).Should(Equal(int32(2)))
		var deployment appsv1.Deployment
		Expect(get(elsewhere, "left-access-gateway", &deployment)).To(Succeed())
		Expect(settingsOf(deployment.Spec.Template.Spec)).To(And(HaveKeyWithValue("BROKER", "https://moved.example.com"), HaveKeyWithValue("CONNECTIONS", `[{"all":true}]`)))

		Expect(w.admin.Delete(w.ctx, broker)).To(Succeed())
		Eventually(readsPolicies(elsewhere, "left"), patience).Should(BeFalse())
		Eventually(replicas(elsewhere, "left"), patience).Should(BeZero())
		Expect(w.admin.Delete(w.ctx, gateway)).To(Succeed())
		Eventually(func() bool { return apierrors.IsNotFound(get(elsewhere, "left", gatewayObject(elsewhere, "left"))) }, patience).Should(BeTrue(), "without a broker it can go")
	})

	It("moves the right to the policies with brokerRef, and takes it away with the resource", func() {
		first := example("first")
		first.SetNamespace(third)
		create(first, example("second"))
		gateway := aGateway(elsewhere, "moves", "")
		set(gateway, "brokerRef", map[string]any{"name": "first", "namespace": third})
		started(gateway)
		at := func(in string) error {
			return get(in, "ai-gateway-moves-access-gateway", &rbacv1.RoleBinding{})
		}
		Expect(at(third)).To(Succeed())
		change(gateway, func() { set(gateway, "brokerRef", map[string]any{"name": "second", "namespace": namespace}) })
		Eventually(func() error { return at(namespace) }, patience).Should(Succeed())
		Expect(apierrors.IsNotFound(at(third))).To(BeTrue())

		Expect(w.admin.Delete(w.ctx, gateway)).To(Succeed())
		Eventually(func() bool { return apierrors.IsNotFound(get(elsewhere, "moves", gatewayObject(elsewhere, "moves"))) }, patience).Should(BeTrue())
		Expect(apierrors.IsNotFound(at(namespace))).To(BeTrue())
	})

	It("lets a gateway go whose broker went with its namespace and the rights of the operator there", func() {
		binding := operatorIn("short-lived")
		create(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "short-lived"}}, binding)
		w.stop()
		w.stop = w.start(namespace, elsewhere, third, "short-lived")
		broker := example("brief")
		broker.SetNamespace("short-lived")
		gateway := aGateway(elsewhere, "outlives", "")
		set(gateway, "brokerRef", map[string]any{"name": "brief", "namespace": "short-lived"})
		create(broker)
		started(gateway)

		Expect(w.admin.Delete(w.ctx, binding)).To(Succeed())
		change(gateway, func() { gateway.SetLabels(map[string]string{"look": "again"}) })
		Eventually(ready(elsewhere, "outlives"), patience).Should(And(HavePrefix("False Failed"), ContainSubstring("forbidden")), "a broker without rights is a mistake")
		Expect(w.admin.Delete(w.ctx, broker)).To(Succeed())
		Eventually(replicas(elsewhere, "outlives"), patience).Should(BeZero())
		Expect(w.admin.Delete(w.ctx, gateway)).To(Succeed())
		Eventually(func() bool {
			return apierrors.IsNotFound(get(elsewhere, "outlives", gatewayObject(elsewhere, "outlives")))
		}, patience).Should(BeTrue())
		w.stop()
		w.stop = w.start(namespace, elsewhere, third)
	})

	It("neither takes over nor removes a binding of somebody else", func() {
		create(example("careful"))
		subjects := []rbacv1.Subject{{Kind: "ServiceAccount", Name: "somebody", Namespace: "default"}}
		binding := &rbacv1.RoleBinding{
			// The marks of a gateway of that name which is long gone.
			ObjectMeta: metav1.ObjectMeta{Name: "ai-gateway-blocked-access-gateway", Namespace: namespace, Labels: map[string]string{"telltale.flanksource.com/access-gateway-uid": "another"}, Annotations: map[string]string{"telltale.flanksource.com/access-gateway": "ai-gateway/blocked"}},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "view"}, Subjects: subjects,
		}
		gateway := aGateway(elsewhere, "blocked", "careful")
		create(binding, gateway)
		Eventually(ready(elsewhere, "blocked"), patience).Should(And(HavePrefix("False Failed RoleBinding:"), ContainSubstring("this gateway did not make")))
		Expect(w.admin.Delete(w.ctx, gateway)).To(Succeed())
		Eventually(func() bool {
			return apierrors.IsNotFound(get(elsewhere, "blocked", gatewayObject(elsewhere, "blocked")))
		}, patience).Should(BeTrue())
		Expect(get(namespace, binding.Name, binding)).To(Succeed())
		Expect(binding.Subjects).To(Equal(subjects))
	})

	It("puts back what somebody changed, and removes what the spec no longer has", func() {
		create(example("steady"))
		gateway := aGateway(elsewhere, "steady", "steady")
		started(gateway)
		binding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "ai-gateway-steady-access-gateway", Namespace: namespace}}
		change(binding, func() {
			binding.Subjects = append(binding.Subjects, rbacv1.Subject{Kind: "ServiceAccount", Name: "somebody", Namespace: "default"})
		})
		Eventually(func() int {
			Expect(get(namespace, binding.Name, binding)).To(Succeed())
			return len(binding.Subjects)
		}, patience).Should(Equal(1))
		Expect(w.admin.Delete(w.ctx, binding)).To(Succeed())
		Eventually(readsPolicies(elsewhere, "steady"), patience).Should(BeTrue())
		deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "steady-access-gateway", Namespace: elsewhere}}
		change(deployment, func() { deployment.Spec.Template.Spec.Containers[0].Image = "example.com/other" })
		Eventually(func() string {
			Expect(get(elsewhere, deployment.Name, deployment)).To(Succeed())
			return deployment.Spec.Template.Spec.Containers[0].Image
		}, patience).Should(Equal(image))

		change(gateway, func() { set(gateway, "kubernetes", map[string]any{"replicas": int64(1)}) })
		for _, one := range []client.Object{ofGatewayAPI("Gateway"), ofGatewayAPI("HTTPRoute"), &policyv1.PodDisruptionBudget{}} {
			Eventually(func() bool { return apierrors.IsNotFound(get(elsewhere, "steady-access-gateway", one)) }, patience).Should(BeTrue())
		}
	})

	Describe("at Cloudflare", func() {
		// says is what the publisher writes, as the pod does.
		says := func(gateway *unstructured.Unstructured, status string) {
			GinkgoHelper()
			Expect(w.admin.Status().Patch(w.ctx, gateway, client.RawPatch(types.MergePatchType, []byte(`{"status":`+status+`}`)))).To(Succeed())
		}
		published := `{"cloudflare":{"account":"acme","worker":"w","store":"s","address":"https://ai.example.com","version":"1","release":"a","before":"","beforeRelease":"","answered":true,"credentials":[{"name":"writing","secret":"w-writing","origin":"https://api.anthropic.com","header":"X-Api-Key"}],"problem":""}}`
		publish := func(name string) (broker, gateway *unstructured.Unstructured) {
			GinkgoHelper()
			broker, gateway = example(name), aGateway(elsewhere, name, name)
			atCloudflare(gateway.Object["spec"].(map[string]any))
			create(broker)
			started(gateway)
			says(gateway, published)
			return broker, gateway
		}
		gone := func(name string) func() bool {
			return func() bool { return apierrors.IsNotFound(get(elsewhere, name, gatewayObject(elsewhere, name))) }
		}

		It("runs one pod that publishes, and says what keeps it from that", func() {
			_, gateway := publish("published")
			var deployment appsv1.Deployment
			Expect(get(elsewhere, "published-access-gateway", &deployment)).To(Succeed())
			Expect(*deployment.Spec.Replicas).To(Equal(int32(1)))
			Expect(deployment.Spec.Strategy.Type).To(Equal(appsv1.RecreateDeploymentStrategyType), "two at once would undo each other's work")
			pod := deployment.Spec.Template.Spec
			Expect(pod.Containers[0].Args).To(Equal([]string{"access", "gateway", "publish"}))
			settings := settingsOf(pod)
			for name, value := range map[string]string{"CLOUDFLARE_ACCOUNT": "acme", "CLOUDFLARE_ZONE": "example.com", "CLOUDFLARE_CONNECTION": "cloudflare-api", "CLOUDFLARE_STORE": "telltale", "WORKER": "ai-gateway-published-access-gateway", "GATEWAY": "https://ai.example.com"} {
				Expect(settings).To(HaveKeyWithValue(name, value))
			}
			Expect(apierrors.IsNotFound(get(elsewhere, "published-access-gateway", &corev1.Service{}))).To(BeTrue())
			for _, verb := range []string{"get", "list", "watch"} {
				Expect(may(elsewhere, "published", verb, elsewhere, "telltale.flanksource.com/accessgateways")).To(BeTrue(), verb)
			}
			says(gateway, `{"cloudflare":{"problem":"the account has no zone example.com"}}`)
			Eventually(ready(elsewhere, "published"), patience).Should(Equal("False NotPublished the account has no zone example.com"))

			change(gateway, func() {
				delete(gateway.Object["spec"].(map[string]any), "cloudflare")
				set(gateway, "kubernetes", map[string]any{})
			})
			Eventually(ready(elsewhere, "published"), patience).Should(HavePrefix("False Refused spec.kubernetes: the gateway still runs at Cloudflare, as the Worker w"))
		})

		It("waits for its publisher before it lets a gateway go", func() {
			_, gateway := publish("deleted")
			Expect(w.admin.Delete(w.ctx, gateway)).To(Succeed())
			Eventually(ready(elsewhere, "deleted"), patience).Should(HavePrefix("False Ending The Worker w is being deleted"))
			Expect(readsPolicies(elsewhere, "deleted")()).To(BeTrue(), "its publisher has its rights until then")
			says(gateway, `{"cloudflare":null}`)
			Eventually(gone("deleted"), patience).Should(BeTrue())
			Expect(readsPolicies(elsewhere, "deleted")()).To(BeFalse())
		})

		It("says how to let one go that cannot be deleted at Cloudflare", func() {
			_, gateway := publish("stuck")
			Expect(w.admin.Delete(w.ctx, gateway)).To(Succeed())
			says(gateway, `{"cloudflare":{"problem":"HTTP 403"}}`)
			Eventually(ready(elsewhere, "stuck"), patience).Should(And(ContainSubstring("could not be deleted at Cloudflare: HTTP 403"), ContainSubstring(accessoperator.Leave+"=true")))
			change(gateway, func() { gateway.SetAnnotations(map[string]string{accessoperator.Leave: "true"}) })
			Eventually(gone("stuck"), patience).Should(BeTrue())
		})

		It("gives a gateway without consent some time to be taken down, and not for ever", func() {
			broker, gateway := publish("unwelcome")
			readsSecrets := func() bool { return may(elsewhere, "unwelcome", "get", elsewhere, "/secrets") }
			since := func() string {
				Expect(get(elsewhere, "unwelcome", gateway)).To(Succeed())
				text, _, _ := unstructured.NestedString(gateway.Object, "status", "withdrawn")
				return text
			}
			change(broker, func() { set(broker, "accessGateway", "https://new.example.com") })
			Eventually(since, patience).ShouldNot(BeEmpty())
			Eventually(readsPolicies(elsewhere, "unwelcome"), patience).Should(BeFalse())
			Eventually(ready(elsewhere, "unwelcome"), patience).Should(HavePrefix("False Refused spec.address"))
			Expect(readsSecrets()).To(BeTrue(), "it needs its API token")
			Expect(replicas(elsewhere, "unwelcome")()).To(Equal(int32(1)))

			says(gateway, `{"withdrawn":"2020-01-01T00:00:00Z"}`)
			Eventually(readsSecrets, patience).Should(BeFalse())
			Eventually(replicas(elsewhere, "unwelcome"), patience).Should(BeZero())

			change(broker, func() { set(broker, "accessGateway", "https://ai.example.com") })
			Eventually(replicas(elsewhere, "unwelcome"), patience).Should(Equal(int32(1)))
			Eventually(since, patience).Should(BeEmpty())
		})
	})

	It("keeps what the pods say in the status, and does not go on writing", func() {
		create(example("quiet"))
		gateway := aGateway(elsewhere, "quiet", "quiet")
		started(gateway)
		settle := func() {
			GinkgoHelper()
			before := int64(-1)
			Eventually(func() bool {
				now := w.writes.Load()
				defer func() { before = now }()
				return now == before
			}, patience, time.Second).Should(BeTrue())
		}
		versions := func() map[string]string {
			made := map[string]string{}
			for _, one := range []client.Object{&appsv1.Deployment{}, &corev1.Service{}, &corev1.ServiceAccount{}, &policyv1.PodDisruptionBudget{}, ofGatewayAPI("Gateway"), ofGatewayAPI("HTTPRoute")} {
				Expect(get(elsewhere, "quiet-access-gateway", one)).To(Succeed())
				made[fmt.Sprintf("%T%s", one, one.GetObjectKind().GroupVersionKind().Kind)] = one.GetResourceVersion()
			}
			var binding rbacv1.RoleBinding
			Expect(get(namespace, "ai-gateway-quiet-access-gateway", &binding)).To(Succeed())
			made["binding"] = binding.ResourceVersion
			return made
		}
		settle()
		before := versions()
		serving := map[string]any{"observedGeneration": int64(1), "roles": []any{map[string]any{"name": "write", "policy": "ai", "ready": true, "reason": ""}}, "connections": []any{map[string]any{"name": "writing-key", "type": "anthropic", "source": "secret"}}}
		patch, err := json.Marshal(map[string]any{"status": map[string]any{"serving": serving}})
		Expect(err).NotTo(HaveOccurred())
		Expect(w.admin.Status().Patch(w.ctx, gateway, client.RawPatch(types.MergePatchType, patch))).To(Succeed())
		written := gateway.GetResourceVersion()
		settle()
		quiet := w.writes.Load()
		Consistently(func() int64 { return w.writes.Load() }, 4*time.Second, 500*time.Millisecond).Should(Equal(quiet), "nothing is asked for without a change")
		Expect(versions()).To(Equal(before))
		Expect(get(elsewhere, "quiet", gateway)).To(Succeed())
		Expect(gateway.GetResourceVersion()).To(Equal(written), "the operator did not write after the pods")

		// Its own part of the status changes, and the rest stays.
		change(gateway, func() { set(gateway, "address", "https://other.example.com") })
		Eventually(ready(elsewhere, "quiet"), patience).Should(HavePrefix("False Refused"))
		Expect(get(elsewhere, "quiet", gateway)).To(Succeed())
		Expect(gateway.Object["status"]).To(HaveKeyWithValue("serving", serving))
	})

	It("looks after all namespaces without a list of them", func() {
		w.stop()
		create(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "anywhere"}}, &rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "telltale-access-operator"},
			RoleRef:    rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "telltale-access-operator"},
			Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: "telltale-access-operator", Namespace: namespace}},
		})
		w.stop = w.start()
		broker := example("everywhere")
		set(broker, "accessGatewayNamespace", "anywhere")
		create(broker)
		// With the hash of a name that is too long for the rest.
		name := strings.Repeat("a", 40)
		gateway := aGateway("anywhere", name, "everywhere")
		started(gateway)
		Expect(readsPolicies("anywhere", name)()).To(BeTrue())
		Expect(w.admin.Delete(w.ctx, gateway)).To(Succeed())
		Eventually(func() bool { return apierrors.IsNotFound(get("anywhere", name, gatewayObject("anywhere", name))) }, patience).Should(BeTrue())
		Expect(readsPolicies("anywhere", name)()).To(BeFalse())
	})
}
