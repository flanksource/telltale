package accessoperator_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/internal/accessoperator"
	"github.com/flanksource/telltale/internal/accessserver"
)

func TestAccessOperator(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access operator")
}

const (
	image     = "ghcr.io/flanksource/telltale:v1"
	namespace = "telltale-access"
	elsewhere = "ai-gateway"
	third     = "somebody-elses"
	patience  = 20 * time.Second
)

func documents(file string) []*unstructured.Unstructured {
	GinkgoHelper()
	data, err := os.ReadFile(filepath.Join("..", "..", "examples", "access-operator", file))
	Expect(err).NotTo(HaveOccurred())
	var all []*unstructured.Unstructured
	for _, document := range bytes.Split(data, []byte("\n---\n")) {
		object := &unstructured.Unstructured{}
		Expect(yaml.UnmarshalStrict(document, &object.Object)).To(Succeed())
		all = append(all, object)
	}
	return all
}

// example is the broker of the examples by another name.
func example(name string) *unstructured.Unstructured {
	GinkgoHelper()
	broker := documents("broker.yaml")[0]
	broker.SetName(name)
	return broker
}

// operating is a real API server with an operator.
type operating struct {
	ctx    context.Context
	config *rest.Config
	admin  client.Client
	// writes counts what the operator asked to change.
	writes atomic.Int64
	stop   func()
	// clustersRole is what the next operator is told of the role for brokers with clusters.
	clustersRole string
}

// may is whether a service account may do something with a resource, which is a group, a
// plural and maybe a subresource and a name.
func (w *operating) may(in, account, verb, where, resource string, name ...string) bool {
	GinkgoHelper()
	group, plural, _ := strings.Cut(resource, "/")
	plural, sub, _ := strings.Cut(plural, "/")
	review := &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{
		User: "system:serviceaccount:" + in + ":" + account, Groups: []string{"system:serviceaccounts", "system:serviceaccounts:" + in, "system:authenticated"},
		ResourceAttributes: &authorizationv1.ResourceAttributes{Namespace: where, Verb: verb, Group: group, Resource: plural, Subresource: sub, Name: strings.Join(name, "")},
	}}
	Expect(w.admin.Create(w.ctx, review)).To(Succeed())
	return review.Status.Allowed
}

// operatorIn lets the operator look after one more namespace, as the example does.
func operatorIn(namespace string) *unstructured.Unstructured {
	GinkgoHelper()
	rights := documents("operator.yaml")
	binding := rights[slices.IndexFunc(rights, func(one *unstructured.Unstructured) bool { return one.GetKind() == "RoleBinding" })]
	binding.SetNamespace(namespace)
	return binding
}

// start runs an operator as a user until the end or until it is stopped.
func (w *operating) start(namespaces ...string) (stop func()) {
	ctx, cancel := context.WithCancel(w.ctx)
	limited := rest.CopyConfig(w.config)
	limited.Impersonate.UserName = "system:serviceaccount:" + namespace + ":telltale-access-operator"
	limited.Wrap(func(next http.RoundTripper) http.RoundTripper { return counting{next, &w.writes} })
	ended := make(chan error, 1)
	options := accessoperator.Options{
		Config: limited, Image: image, Namespaces: namespaces, Health: "0",
		GatewayRole: "telltale-access-gateway", GatewayPoliciesRole: "telltale-access-gateway-policies", BrokerClustersRole: w.clustersRole,
	}
	go func() { ended <- accessoperator.Run(ctx, options) }()
	return sync.OnceFunc(func() {
		cancel()
		Eventually(ended, patience).Should(Receive(BeNil()))
	})
}

type counting struct {
	next   http.RoundTripper
	writes *atomic.Int64
}

func (c counting) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet {
		c.writes.Add(1)
	}
	return c.next.RoundTrip(r)
}

func set(broker *unstructured.Unstructured, field string, value any) {
	GinkgoHelper()
	Expect(unstructured.SetNestedField(broker.Object, value, "spec", field)).To(Succeed())
}

func ofGatewayAPI(kind string) *unstructured.Unstructured {
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: kind})
	return object
}

// gatewayCRD is one of the Gateway API without its schema.
func gatewayCRD(kind, plural string) *apiextensionsv1.CustomResourceDefinition {
	keep := true
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: plural + ".gateway.networking.k8s.io", Annotations: map[string]string{"api-approved.kubernetes.io": "unapproved, for a test"}},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: "gateway.networking.k8s.io", Scope: apiextensionsv1.NamespaceScoped,
			Names: apiextensionsv1.CustomResourceDefinitionNames{Kind: kind, ListKind: kind + "List", Plural: plural, Singular: strings.ToLower(kind)},
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{Name: "v1", Served: true, Storage: true, Schema: &apiextensionsv1.CustomResourceValidation{
				OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{Type: "object", XPreserveUnknownFields: &keep},
			}}},
		},
	}
}

// starts is whether the broker takes the settings of a pod.
func starts(settings map[string]string) error {
	GinkgoHelper()
	secrets := GinkgoT().TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	Expect(err).NotTo(HaveOccurred())
	der, err := x509.MarshalPKCS8PrivateKey(key)
	Expect(err).NotTo(HaveOccurred())
	Expect(os.WriteFile(filepath.Join(secrets, "SIGNING_KEY"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)).To(Succeed())
	_, err = accessserver.New(accessserver.Options{
		Setting: func(name string) string { return settings[name] }, Secrets: secrets, Database: filepath.Join(secrets, "access.db"),
		Resources: fake.NewSimpleDynamicClient(runtime.NewScheme()), Namespace: namespace, Transport: http.DefaultTransport, Log: func(any) {},
	})
	return err
}

var _ = Describe("the CRD", func() {
	DescribeTable("is the one `task generate` writes", func(generate func() ([]byte, error), file string) {
		generated, err := generate()
		Expect(err).NotTo(HaveOccurred())
		committed, err := os.ReadFile(filepath.Join("..", "..", file))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(committed)).To(Equal(string(generated)), "run `task generate`")
	},
		Entry("of a broker", accessoperator.CRD, accessoperator.CRDFile),
		Entry("of a gateway", accessoperator.GatewayCRD, accessoperator.GatewayCRDFile),
	)
})

// A real API server, where the operator may do what the example says and nothing
// else. Nothing runs pods there.
var _ = Describe("the operator", Ordered, func() {
	var (
		w     = &operating{}
		ctx   context.Context
		admin client.Client
	)

	BeforeAll(func() {
		ctx = context.Background()
		binaries, err := envtest.SetupEnvtestDefaultBinaryAssetsDirectory()
		Expect(err).NotTo(HaveOccurred())
		cluster := &envtest.Environment{
			DownloadBinaryAssets: true, DownloadBinaryAssetsVersion: "v1.35.0", BinaryAssetsDirectory: binaries,
			CRDDirectoryPaths: []string{filepath.Join("..", "..", "crds")}, ErrorIfCRDPathMissing: true,
			CRDs: []*apiextensionsv1.CustomResourceDefinition{gatewayCRD("Gateway", "gateways"), gatewayCRD("HTTPRoute", "httproutes")},
		}
		config, err := cluster.Start()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(cluster.Stop)
		admin, err = client.New(config, client.Options{})
		Expect(err).NotTo(HaveOccurred())
		for _, object := range documents("operator.yaml") {
			Expect(admin.Create(ctx, object)).To(Succeed(), object.GetKind())
		}

		Expect(admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: third}})).To(Succeed())
		Expect(admin.Create(ctx, operatorIn(third))).To(Succeed())

		w.ctx, w.config, w.admin, w.clustersRole = ctx, config, admin, "telltale-access-broker-clusters"
		w.stop = w.start(namespace, elsewhere, third)
		// Before the API server stops, which waits for watches.
		DeferCleanup(func() { w.stop() })
	})

	get := func(name string, object client.Object) error {
		return admin.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, object)
	}
	ready := func(name string) func() string {
		return func() string {
			broker := example(name)
			if err := get(name, broker); err != nil {
				return err.Error()
			}
			conditions, _, _ := unstructured.NestedSlice(broker.Object, "status", "conditions")
			if len(conditions) != 1 {
				return "no status"
			}
			one := conditions[0].(map[string]any)
			return strings.Join([]string{one["status"].(string), one["reason"].(string), one["message"].(string)}, " ")
		}
	}

	It("makes a broker that takes the settings of its resource, and says when it runs", func() {
		broker := example("whole")
		set(broker, "gcpProvider", "projects/1/locations/global/workloadIdentityPools/p/providers/$(HOME)")
		set(broker, "serviceAccount", map[string]any{"annotations": map[string]any{"cloud": "me"}})
		Expect(admin.Create(ctx, broker)).To(Succeed())
		Eventually(ready("whole"), patience).Should(Equal("False Starting The broker is starting"))

		var deployment appsv1.Deployment
		Expect(get("whole", &deployment)).To(Succeed())
		pod := deployment.Spec.Template.Spec
		Expect(pod.Containers[0].Image).To(Equal(image))
		Expect(pod.ServiceAccountName).To(Equal("whole"))
		settings := map[string]string{}
		for _, one := range pod.Containers[0].Env {
			// As Kubernetes reads them.
			settings[one.Name] = strings.ReplaceAll(one.Value, "$$", "$")
		}
		Expect(settings["GCP_PROVIDER"]).To(HaveSuffix("/$(HOME)"))
		Expect(starts(settings)).To(Succeed())

		var account corev1.ServiceAccount
		Expect(get("whole", &account)).To(Succeed())
		Expect(account.Annotations).To(HaveKeyWithValue("cloud", "me"))
		var role rbacv1.Role
		Expect(get("whole", &role)).To(Succeed())
		Expect(settings["CLUSTER_CONNECTIONS"]).To(Equal(`[{"matchLabels":{"access":"clusters"}}]`))
		var binding, clusters rbacv1.RoleBinding
		Expect(get("whole", &binding)).To(Succeed())
		Expect(get("whole-clusters", &clusters)).To(Succeed())
		Expect(clusters.RoleRef).To(Equal(rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "telltale-access-broker-clusters"}))
		Expect(w.may(namespace, "whole", "watch", namespace, "mission-control.flanksource.com/connections")).To(BeTrue())
		Expect(w.may(namespace, "whole", "get", namespace, "/configmaps")).To(BeTrue())
		Expect(w.may(namespace, "whole", "get", namespace, "/secrets")).To(BeFalse())
		var service corev1.Service
		Expect(get("whole", &service)).To(Succeed())
		listener, route := ofGatewayAPI("Gateway"), ofGatewayAPI("HTTPRoute")
		Expect(get("whole", listener)).To(Succeed())
		Expect(get("whole", route)).To(Succeed())
		Expect(listener.GetAnnotations()).To(HaveKeyWithValue("cert-manager.io/cluster-issuer", "letsencrypt"))
		listeners, _, _ := unstructured.NestedSlice(listener.Object, "spec", "listeners")
		Expect(listeners[0]).To(HaveKeyWithValue("hostname", "access.example.com"))
		for _, owned := range []client.Object{&deployment, &account, &role, &binding, &clusters, &service, listener, route} {
			Expect(metav1.IsControlledBy(owned, broker)).To(BeTrue(), "it goes with the resource")
		}
		var claim corev1.PersistentVolumeClaim
		Expect(get("whole", &claim)).To(Succeed())
		Expect(claim.OwnerReferences).To(BeEmpty(), "the record of the grants stays")

		deployment.Status = appsv1.DeploymentStatus{ObservedGeneration: deployment.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
		Expect(admin.Status().Update(ctx, &deployment)).To(Succeed())
		Eventually(ready("whole"), patience).Should(Equal("True Running The broker is running"))
	})

	It("puts back what somebody changed, and follows its resource", func() {
		broker := example("followed")
		Expect(admin.Create(ctx, broker)).To(Succeed())
		var deployment appsv1.Deployment
		Eventually(func() error {
			if err := get("followed", &deployment); err != nil {
				return err
			}
			deployment.Spec.Template.Spec.Containers[0].Image = "example.com/other"
			return admin.Update(ctx, &deployment)
		}, patience).Should(Succeed())
		Eventually(func() string {
			Expect(get("followed", &deployment)).To(Succeed())
			return deployment.Spec.Template.Spec.Containers[0].Image
		}, patience).Should(Equal(image))
		Eventually(func() error { return get("followed", ofGatewayAPI("HTTPRoute")) }, patience).Should(Succeed())

		Eventually(func() error {
			Expect(get("followed", broker)).To(Succeed())
			unstructured.RemoveNestedField(broker.Object, "spec", "route")
			unstructured.RemoveNestedField(broker.Object, "spec", "gcpProvider")
			unstructured.RemoveNestedField(broker.Object, "spec", "clusters")
			return admin.Update(ctx, broker)
		}, patience).Should(Succeed())
		for _, kind := range []string{"Gateway", "HTTPRoute"} {
			Eventually(func() bool { return apierrors.IsNotFound(get("followed", ofGatewayAPI(kind))) }, patience).Should(BeTrue(), kind)
		}
		Expect(get("followed", &deployment)).To(Succeed())
		for _, one := range deployment.Spec.Template.Spec.Containers[0].Env {
			Expect(one.Name).NotTo(Equal("GCP_PROVIDER"))
		}
		Expect(apierrors.IsNotFound(get("followed-clusters", &rbacv1.RoleBinding{}))).To(BeTrue())
		Expect(w.may(namespace, "followed", "get", namespace, "mission-control.flanksource.com/connections")).To(BeFalse(), "without clusters it reads no Connections")
	})

	It("has no rights to what it gives away", func() {
		type right struct{ verb, resource, name string }
		allowed := map[right]bool{}
		for _, one := range []right{
			{"get", "/secrets", ""}, {"list", "/secrets", ""}, {"get", "/configmaps", ""}, {"list", "/configmaps", ""},
			{"get", "mission-control.flanksource.com/connections", ""}, {"list", "mission-control.flanksource.com/connections", ""}, {"watch", "mission-control.flanksource.com/connections", ""},
			{"create", "/serviceaccounts/token", ""}, {"create", "/pods", ""}, {"escalate", "rbac.authorization.k8s.io/roles", ""},
			{"bind", "rbac.authorization.k8s.io/clusterroles", "telltale-access-gateway"}, {"bind", "rbac.authorization.k8s.io/clusterroles", "telltale-access-gateway-policies"},
			{"bind", "rbac.authorization.k8s.io/clusterroles", "telltale-access-broker-clusters"}, {"bind", "rbac.authorization.k8s.io/clusterroles", "cluster-admin"},
		} {
			for _, where := range []string{namespace, elsewhere} {
				if w.may(namespace, "telltale-access-operator", one.verb, where, one.resource, one.name) {
					allowed[one] = true
				}
			}
		}
		Expect(allowed).To(Equal(map[right]bool{
			{"bind", "rbac.authorization.k8s.io/clusterroles", "telltale-access-gateway"}:          true,
			{"bind", "rbac.authorization.k8s.io/clusterroles", "telltale-access-gateway-policies"}: true,
			{"bind", "rbac.authorization.k8s.io/clusterroles", "telltale-access-broker-clusters"}:  true,
		}))
	})

	It("refuses a broker with clusters if it was not told their role", func() {
		w.stop()
		w.clustersRole = ""
		w.stop = w.start(namespace, elsewhere, third)
		plain := example("plain")
		unstructured.RemoveNestedField(plain.Object, "spec", "clusters")
		Expect(admin.Create(ctx, plain)).To(Succeed())
		Expect(admin.Create(ctx, example("untold"))).To(Succeed())
		Eventually(ready("untold"), patience).Should(And(HavePrefix("False Refused spec.clusters"), ContainSubstring("--broker-clusters-role")))
		Eventually(ready("plain"), patience).Should(HavePrefix("False Starting"))
		Expect(apierrors.IsNotFound(get("untold", &corev1.ServiceAccount{}))).To(BeTrue())
		w.stop()
		w.clustersRole = "telltale-access-broker-clusters"
		w.stop = w.start(namespace, elsewhere, third)
		Eventually(ready("untold"), patience).Should(HavePrefix("False Starting"))
	})

	DescribeTable("refuses a namespace of a gateway that can't be meant", func(name, address, gateway, want string) {
		broker := example(name)
		set(broker, "accessGateway", address)
		set(broker, "accessGatewayNamespace", gateway)
		Expect(admin.Create(ctx, broker)).To(Succeed())
		Eventually(ready(name), patience).Should(And(HavePrefix("False Refused spec.accessGatewayNamespace"), ContainSubstring(want)))
	},
		Entry("no name of one", "gateway-misnamed", "https://ai.example.com", "Not_One", "not the name of a namespace"),
		Entry("without an address", "gateway-unnamed", "", elsewhere, "needs spec.accessGateway"),
		Entry("its own", "gateway-beside", "https://ai.example.com", namespace, "a namespace of its own"),
	)

	It("makes nothing of a resource that a broker would not start with", func() {
		broker := example("refused")
		set(broker, "address", "http://access.example.com")
		set(broker, "administrators", []any{map[string]any{"provider": "google"}, map[string]any{}})
		set(broker, "clusters", []any{map[string]any{"types": []any{"http"}}})
		Expect(admin.Create(ctx, broker)).To(Succeed())
		Eventually(ready("refused"), patience).Should(And(HavePrefix("False Refused"), ContainSubstring("spec.address"), ContainSubstring("spec.administrators[1]"), ContainSubstring("spec.clusters[0]")))
		Expect(apierrors.IsNotFound(get("refused", &appsv1.Deployment{}))).To(BeTrue())
	})

	It("does not take over what it did not make", func() {
		Expect(admin.Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "taken", Namespace: namespace}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 1}}}})).To(Succeed())
		Expect(admin.Create(ctx, example("taken"))).To(Succeed())
		Eventually(ready("taken"), patience).Should(And(HavePrefix("False Failed Service:"), ContainSubstring("this broker did not make")))
		var service corev1.Service
		Expect(get("taken", &service)).To(Succeed())
		Expect(service.Spec.Ports[0].Port).To(Equal(int32(1)))
		// It would be tried again and again.
		Expect(admin.Delete(ctx, example("taken"))).To(Succeed())
	})

	gatewaySpecs(w)
})
