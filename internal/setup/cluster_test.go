package setup_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/flanksource/telltale/internal/setup"
)

// A real API server, where the server may do what the chart says and nothing else.
var _ = Describe("a cluster", Ordered, func() {
	var (
		admin client.Client
		c     setup.Cluster
		ctx   = context.Background()
	)

	BeforeAll(func() {
		binaries, err := envtest.SetupEnvtestDefaultBinaryAssetsDirectory()
		Expect(err).NotTo(HaveOccurred())
		environment := &envtest.Environment{
			DownloadBinaryAssets: true, DownloadBinaryAssetsVersion: "v1.35.0", BinaryAssetsDirectory: binaries,
			CRDDirectoryPaths: []string{filepath.Join("..", "..", "crds")}, ErrorIfCRDPathMissing: true,
		}
		config, err := environment.Start()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(environment.Stop)
		admin, err = client.New(config, client.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop"}})).To(Succeed())

		var out, problems bytes.Buffer
		helm := exec.Command("helm", "template", "telltale", filepath.Join("..", "..", "chart"), "--namespace", "shop", "--set", "setup.enabled=true")
		helm.Stdout, helm.Stderr = &out, &problems
		Expect(helm.Run()).To(Succeed(), problems.String())
		decoder := yaml.NewYAMLOrJSONDecoder(&out, 4096)
		for {
			one := &unstructured.Unstructured{}
			if err := decoder.Decode(one); errors.Is(err, io.EOF) {
				break
			} else {
				Expect(err).NotTo(HaveOccurred())
			}
			if len(one.Object) > 0 {
				one.SetNamespace("shop")
				Expect(admin.Create(ctx, one)).To(Succeed(), one.GetKind())
			}
		}

		limited := rest.CopyConfig(config)
		limited.Impersonate.UserName = "system:serviceaccount:shop:telltale-server"
		limited.Impersonate.Groups = []string{"system:authenticated"}
		c, err = setup.NewCluster(limited, "shop")
		Expect(err).NotTo(HaveOccurred())
	})

	It("lets the server make a broker with the chart's rights, once", func() {
		w := &world{now: time.Now()}
		var err error
		w.Service, w.code, err = setup.New(ctx, setup.Options{Cluster: c, Release: "telltale", Poll: 50 * time.Millisecond, Patience: 300 * time.Millisecond})
		Expect(err).NotTo(HaveOccurred())
		token := w.signedIn()
		Eventually(func() bool { return w.Status(ctx, token).CanApply }, 10*time.Second).Should(BeTrue())

		plan, err := w.PlanAccess(token, accessInput())
		Expect(err).NotTo(HaveOccurred())
		id, err := w.Apply(ctx, token, plan.ID)
		Expect(err).NotTo(HaveOccurred())
		run := w.ended(token, id)
		Expect(run.State).To(Equal("done"), run.Error)
		Expect(run.Result.Next[0].Title).To(ContainSubstring("No operator has looked at the broker yet"))

		var made corev1.Secret
		Expect(admin.Get(ctx, client.ObjectKey{Namespace: "shop", Name: "telltale-access"}, &made)).To(Succeed())
		Expect(string(made.Data["GOOGLE_CLIENT_SECRET"])).To(Equal(secret))

		again, err := w.PlanAccess(token, accessInput())
		Expect(err).NotTo(HaveOccurred())
		_, err = w.Apply(ctx, token, again.ID)
		Expect(err).To(problem(409, "", "Secret telltale-access is there already"))

		_, err = c.Deployment(ctx, "telltale-server")
		Expect(apierrors.IsForbidden(err)).To(BeTrue())
		none, err := c.Deployment(ctx, "telltale-ledger")
		Expect(err).NotTo(HaveOccurred())
		Expect(none).To(BeNil())
	})

	It("makes nothing else, and nowhere else", func() {
		pod := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "x"}}}
		Expect(c.Create(ctx, pod, false)).To(MatchError(ContainSubstring("does not make a Pod")))
		elsewhere := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"name": "x", "namespace": "default"}}}
		Expect(c.Create(ctx, elsewhere, false)).NotTo(Succeed())
		Expect(apierrors.IsNotFound(admin.Get(ctx, client.ObjectKey{Namespace: "default", Name: "x"}, &corev1.Secret{}))).To(BeTrue())
	})
})
