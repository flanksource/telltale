package accessgateway_test

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/flanksource/telltale/internal/accessgateway"
	"github.com/flanksource/telltale/internal/accessresources"
)

// connectionCRD is Mission Control's without its schema.
func connectionCRD() *apiextensionsv1.CustomResourceDefinition {
	keep := true
	return &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "connections.mission-control.flanksource.com"},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: accessresources.Connections.Group, Scope: apiextensionsv1.NamespaceScoped,
			Names: apiextensionsv1.CustomResourceDefinitionNames{Kind: "Connection", ListKind: "ConnectionList", Plural: "connections", Singular: "connection"},
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{{Name: "v1", Served: true, Storage: true, Schema: &apiextensionsv1.CustomResourceValidation{
				OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{Type: "object", XPreserveUnknownFields: &keep},
			}}},
		},
	}
}

func rule(group string, verbs []string, resources ...string) rbacv1.PolicyRule {
	return rbacv1.PolicyRule{APIGroups: []string{group}, Verbs: verbs, Resources: resources}
}

// A real API server, where the gateway may do what the operator binds and nothing else.
var _ = It("serves with the rights that the operator gives it, and leaves the operator's part of the status", func(ctx SpecContext) {
	binaries, err := envtest.SetupEnvtestDefaultBinaryAssetsDirectory()
	Expect(err).NotTo(HaveOccurred())
	cluster := &envtest.Environment{
		DownloadBinaryAssets: true, DownloadBinaryAssetsVersion: "v1.35.0", BinaryAssetsDirectory: binaries,
		CRDDirectoryPaths: []string{filepath.Join("..", "..", "crds")}, ErrorIfCRDPathMissing: true, CRDs: []*apiextensionsv1.CustomResourceDefinition{connectionCRD()},
	}
	config, err := cluster.Start()
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(cluster.Stop)
	admin, err := client.New(config, client.Options{})
	Expect(err).NotTo(HaveOccurred())
	read := []string{"get", "list", "watch"}
	own := resource(`
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessGateway
metadata: {name: ai, namespace: ai}
spec:
  address: https://gateway.example.com
  brokerRef: {name: telltale-access, namespace: access}
  connections: [{matchLabels: {gateway: ai}}]
  kubernetes: {}
`)
	w := newWorld()
	w.policies = []*unstructured.Unstructured{policyOf("ai", 1, invoices, orders)}
	who := []rbacv1.Subject{{Kind: "ServiceAccount", Name: "ai", Namespace: "ai"}}
	for _, object := range []client.Object{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ai"}}, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "access"}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "access-gateway"}, Rules: []rbacv1.PolicyRule{
			rule("", []string{"get"}, "secrets", "configmaps"), rule("mission-control.flanksource.com", read, "connections"),
			rule("telltale.flanksource.com", []string{"get"}, "accessgateways"), rule("telltale.flanksource.com", []string{"patch"}, "accessgateways/status")}},
		&rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "access-gateway-policies"}, Rules: []rbacv1.PolicyRule{rule("telltale.flanksource.com", read, "accesspolicies")}},
		&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "ai", Namespace: "ai"}, Subjects: who, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "access-gateway"}},
		&rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "ai-ai", Namespace: "access"}, Subjects: who, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "access-gateway-policies"}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "keys", Namespace: "ai"}, StringData: map[string]string{"billing": "billing-key"}},
		connection("billing", billingSpec), w.policies[0].DeepCopy(), own,
	} {
		object.SetCreationTimestamp(metav1.Time{})
		object.SetGeneration(0)
		Expect(admin.Create(ctx, object)).To(Succeed(), object.GetName())
	}
	Expect(unstructured.SetNestedSlice(own.Object, []any{map[string]any{"type": "Ready", "status": "True", "reason": "Running", "message": "m", "lastTransitionTime": "2030-01-01T00:00:00Z"}}, "status", "conditions")).To(Succeed())
	Expect(admin.Status().Update(ctx, own)).To(Succeed())

	limited := rest.CopyConfig(config)
	limited.Impersonate.UserName = "system:serviceaccount:ai:ai"
	options := w.options()
	options.Config = limited
	options.Resources, err = dynamic.NewForConfig(limited)
	Expect(err).NotTo(HaveOccurred())
	options.Kubernetes, err = kubernetes.NewForConfig(limited)
	Expect(err).NotTo(HaveOccurred())
	w.server, err = accessgateway.New(options)
	Expect(err).NotTo(HaveOccurred())
	running, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- w.server.Run(running) }()
	// Before the API server stops, which waits for watches.
	DeferCleanup(func() {
		stop()
		Eventually(ended, "10s").Should(Receive(BeNil()))
		Expect(w.server.Close(context.Background())).To(Succeed())
	})

	reasons := func() string {
		Expect(admin.Get(ctx, client.ObjectKeyFromObject(own), own)).To(Succeed())
		roles, _, _ := unstructured.NestedSlice(own.Object, "status", "serving", "roles")
		var all []string
		for _, role := range roles {
			all = append(all, role.(map[string]any)["name"].(string)+": "+role.(map[string]any)["reason"].(string))
		}
		return strings.Join(all, ", ")
	}
	Eventually(reasons, "20s", "200ms").Should(Equal("invoices: , orders: the gateway selects no connection orders"), w.logged)
	conditions, _, _ := unstructured.NestedSlice(own.Object, "status", "conditions")
	Expect(conditions).To(HaveLen(1))
	answer := w.get("invoices")
	Expect(answer.Code).To(Equal(http.StatusOK), w.logged())
	Expect(w.requests()[0].authorization).To(Equal("Bearer billing-key"))

	billing := connection("billing", billingSpec)
	Expect(admin.Get(ctx, client.ObjectKeyFromObject(billing), billing)).To(Succeed())
	billing.SetLabels(nil)
	Expect(admin.Update(ctx, billing)).To(Succeed())
	Eventually(reasons, "20s", "200ms").Should(HavePrefix("invoices: the gateway selects no connection billing"))
}, SpecTimeout(5*time.Minute))
