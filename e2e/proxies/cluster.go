package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

const kubernetesVersion = "v1.35.0"

// kubeconfig has a placeholder for a token. Its proxy-url reaches an API server on
// this machine too, which HTTPS_PROXY does not.
const kubeconfig = `apiVersion: v1
kind: Config
current-context: shop
clusters: [{name: shop, cluster: {server: %q, certificate-authority: ca.pem, proxy-url: %q}}]
users: [{name: agent, user: {token: cluster_placeholder}}]
contexts: [{name: shop, context: {cluster: shop, user: agent}}]
`

// startCluster starts an API server with a pod in the namespaces shop and other,
// and writes the connection of its administrator and the kubeconfig of an agent.
func startCluster(files *writer, made *world) (stop func() error, err error) {
	// Shared with setup-envtest, or each start would download them again.
	binaries, err := envtest.SetupEnvtestDefaultBinaryAssetsDirectory()
	if err != nil {
		return nil, err
	}
	cluster := &envtest.Environment{DownloadBinaryAssets: true, DownloadBinaryAssetsVersion: kubernetesVersion, BinaryAssetsDirectory: binaries}
	admin, err := cluster.Start()
	if err != nil {
		_ = cluster.Stop()
		return nil, err
	}
	client, err := kubernetes.NewForConfig(admin)
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	for _, namespace := range []string{"shop", "other"} {
		if _, err := client.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}, metav1.CreateOptions{}); err != nil {
			return nil, err
		}
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "checkout"}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "main", Image: "none"}}}}
		if _, err := client.CoreV1().Pods(namespace).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
			return nil, err
		}
	}
	server := admin.Host
	if !strings.Contains(server, "://") {
		server = "https://" + server
	}
	block := func(name string, value []byte) string {
		return "      " + name + ":\n        value: |\n" + indent(string(value), "          ")
	}
	files.connection("cluster", "http:\n    url: "+server+"\n    tls:\n"+block("ca", admin.CAData)+block("cert", admin.CertData)+block("key", admin.KeyData))
	files.text("kubeconfig", fmt.Sprintf(kubeconfig, server, made.Callers["coder"]))
	made.Kubeconfig, made.Kubectl = filepath.Join(files.dir, "kubeconfig"), cluster.ControlPlane.KubectlPath
	return cluster.Stop, nil
}
