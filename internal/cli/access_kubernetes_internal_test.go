package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/delivery"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// kubernetesVersion must be 1.34 or later: before, the guide's configuration was
// not v1 yet.
const kubernetesVersion = "v1.35.0"

// guideDocument is the YAML of a kind that the Kubernetes guide tells people to
// apply.
func guideDocument(kind string, into any) {
	GinkgoHelper()
	guide, err := os.ReadFile("../../docs/access-proxy/kubernetes.md")
	Expect(err).NotTo(HaveOccurred())
	for _, part := range strings.Split(string(guide), "```yaml\n")[1:] {
		document, _, _ := strings.Cut(part, "```")
		if strings.Contains(document, "\nkind: "+kind+"\n") {
			Expect(yaml.UnmarshalStrict([]byte(document), into)).To(Succeed())
			return
		}
	}
	Fail("the guide has no " + kind)
}

// A real API server trusts the broker as the guide says, and kubectl uses what
// `access exec` gives it.
var _ = Describe("access exec with a real cluster", Ordered, func() {
	var (
		ctx     = context.Background()
		cluster *envtest.Environment
		signer  *issuer.Issuer
		given   *delivery.Delivery
	)
	ada := &identity.Caller{Provider: "google", Subject: "1", Client: "cli", Claims: jwt.MapClaims{"email": "ada@example.com", "email_verified": true}}

	BeforeAll(func() {
		var serve http.Handler
		published := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serve.ServeHTTP(w, r) }))
		DeferCleanup(published.Close)
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		signer, err = issuer.New(issuer.Options{Address: published.URL, Keys: []*rsa.PrivateKey{key}})
		Expect(err).NotTo(HaveOccurred())
		serve = signer

		trust := map[string]any{}
		guideDocument("AuthenticationConfiguration", &trust)
		at := trust["jwt"].([]any)[0].(map[string]any)["issuer"].(map[string]any)
		Expect(at).To(Equal(map[string]any{"url": "https://access.example.com", "audiences": []any{"telltale:staging"}}))
		at["url"] = published.URL
		at["certificateAuthority"] = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: published.Certificate().Raw}))
		written, err := yaml.Marshal(trust)
		Expect(err).NotTo(HaveOccurred())
		file := filepath.Join(GinkgoT().TempDir(), "authentication.yaml")
		Expect(os.WriteFile(file, written, 0o600)).To(Succeed())

		// Shared with setup-envtest, or each run would download them again.
		binaries, err := envtest.SetupEnvtestDefaultBinaryAssetsDirectory()
		Expect(err).NotTo(HaveOccurred())
		cluster = &envtest.Environment{DownloadBinaryAssets: true, DownloadBinaryAssetsVersion: kubernetesVersion, BinaryAssetsDirectory: binaries}
		cluster.ControlPlane.GetAPIServer().Configure().Set("authentication-config", file)
		admin, err := cluster.Start()
		DeferCleanup(func() error { return cluster.Stop() })
		Expect(err).NotTo(HaveOccurred())

		server := admin.Host
		if !strings.Contains(server, "://") {
			server = "https://" + server
		}
		given, err = delivery.New(delivery.Options{Issuer: signer, Transport: http.DefaultTransport, Clusters: map[string]delivery.Cluster{
			"staging": {Server: server, CA: string(admin.CAData)}, "production": {Server: server, CA: string(admin.CAData)},
		}})
		Expect(err).NotTo(HaveOccurred())

		client, err := kubernetes.NewForConfig(admin)
		Expect(err).NotTo(HaveOccurred())
		var binding rbacv1.RoleBinding
		guideDocument("RoleBinding", &binding)
		Expect(binding.Namespace).To(Equal("orders"))
		for _, namespace := range []string{"orders", "inventory"} {
			Expect(client.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}, metav1.CreateOptions{})).Error().NotTo(HaveOccurred())
			Expect(client.CoreV1().Pods(namespace).Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "checkout"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "main", Image: "none"}}}}, metav1.CreateOptions{})).Error().NotTo(HaveOccurred())
			Expect(client.RbacV1().Roles(namespace).Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: binding.RoleRef.Name}, Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods", "pods/log"}, Verbs: []string{"get", "list"}}}}, metav1.CreateOptions{})).Error().NotTo(HaveOccurred())
		}
		Expect(client.RbacV1().RoleBindings(binding.Namespace).Create(ctx, &binding, metav1.CreateOptions{})).Error().NotTo(HaveOccurred())
	})

	// kubectl is run with the credential of a role on a cluster.
	kubectl := func(role, name string, until time.Time, args ...string) (string, string, error) {
		GinkgoHelper()
		made, err := given.Deliver(ctx, ada, &broker.Lease{Grant: broker.Grant{Role: role}, Until: until,
			Target: access.Target{Kubernetes: &access.Kubernetes{Cluster: name, Role: "log-reader", Namespaces: []string{"orders"}}}})
		Expect(err).NotTo(HaveOccurred())
		var out, notes bytes.Buffer
		cmd := newAccessCommand(accessSignIn{})
		cmd.SetContext(ctx)
		cmd.SetOut(&out)
		cmd.SetErr(&notes)
		err = runWith(cmd, made, append([]string{cluster.ControlPlane.KubectlPath}, args...))
		return out.String(), notes.String(), err
	}
	soon := func() time.Time { return time.Now().Add(broker.CredentialLifetime) }

	It("is known by its role and its person", func() {
		out, notes, err := kubectl("inspect-orders", "staging", soon(), "auth", "whoami", "-o", "yaml")
		Expect(err).NotTo(HaveOccurred(), notes)
		var review struct {
			Status struct {
				UserInfo struct {
					Username string
					Groups   []string
				}
			}
		}
		Expect(yaml.Unmarshal([]byte(out), &review)).To(Succeed())
		Expect(review.Status.UserInfo.Username).To(Equal("telltale:role:inspect-orders:ada@example.com"))
		Expect(review.Status.UserInfo.Groups).To(ConsistOf("telltale:inspect-orders", "system:authenticated"))
	})

	It("does what the role is bound to", func() {
		out, notes, err := kubectl("inspect-orders", "staging", soon(), "get", "pods", "-n", "orders", "-o", "name")
		Expect(err).NotTo(HaveOccurred(), notes)
		Expect(out).To(Equal("pod/checkout\n"))
	})

	DescribeTable("is forbidden everything else", func(role string, args ...string) {
		_, notes, err := kubectl(role, "staging", soon(), args...)
		Expect(err).To(MatchError(&ExitError{Code: 1}))
		Expect(notes).To(ContainSubstring("(Forbidden)"))
	},
		Entry("another namespace", "inspect-orders", "get", "pods", "-n", "inventory"),
		Entry("another verb", "inspect-orders", "delete", "pod", "checkout", "-n", "orders"),
		Entry("another role", "incident-admin", "get", "pods", "-n", "orders"),
	)

	It("is not accepted with the token of another cluster", func() {
		_, notes, err := kubectl("inspect-orders", "production", soon(), "get", "pods", "-n", "orders")
		Expect(err).To(MatchError(&ExitError{Code: 1}))
		Expect(notes).To(ContainSubstring("Unauthorized"))
	})

	It("is not accepted once it is over, though the server had accepted it", func() {
		until := time.Now().Add(3 * time.Second)
		token, err := signer.Sign(issuer.Token{Subject: "role:inspect-orders:ada@example.com", Audience: "telltale:staging", Groups: []string{"telltale:inspect-orders"}, Until: until})
		Expect(err).NotTo(HaveOccurred())
		staging := given.Clusters["staging"]
		client, err := kubernetes.NewForConfig(&rest.Config{Host: staging.Server, BearerToken: token, TLSClientConfig: rest.TLSClientConfig{CAData: []byte(staging.CA)}})
		Expect(err).NotTo(HaveOccurred())
		read := func() error {
			_, err := client.CoreV1().Pods("orders").List(ctx, metav1.ListOptions{})
			return err
		}
		Expect(read()).To(Succeed())
		// The server remembers for a few seconds whom it has accepted.
		Eventually(read, "20s", "200ms").Should(MatchError(ContainSubstring("Unauthorized")))
		GinkgoWriter.Printf("refused %s after its end\n", time.Since(until).Round(100*time.Millisecond))
		Expect(time.Now()).To(BeTemporally(">=", until.Truncate(time.Second)))
	})
})
