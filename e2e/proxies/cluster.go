package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// kubeconfig has a placeholder for a token. Its proxy-url reaches an API server on
// this machine too, which HTTPS_PROXY does not.
const kubeconfig = `apiVersion: v1
kind: Config
current-context: shop
clusters: [{name: shop, cluster: {server: %q, certificate-authority: ca.pem, proxy-url: %q}}]
users: [{name: agent, user: {token: cluster_placeholder}}]
contexts: [{name: shop, context: {cluster: shop, user: agent}}]
`

// cluster writes the connection of the administrator of the API server at address,
// and the kubeconfig of an agent who reaches it through proxy. log is where deps
// keeps its log, beside the certificate that it made with its authority.
func (w *writer) cluster(address, log, token, proxy string) (string, error) {
	ca, err := os.ReadFile(filepath.Join(filepath.Dir(log), "..", "data", "certs", "apiserver.crt"))
	if err != nil {
		return "", err
	}
	w.connection("cluster", fmt.Sprintf("http:\n    url: https://%s\n    bearer: {value: %q}\n    tls:\n      ca:\n        value: |\n%s", address, token, indent(string(ca), "          ")))
	w.text("kubeconfig", fmt.Sprintf(kubeconfig, "https://"+address, proxy))
	return filepath.Join(w.dir, "kubeconfig"), nil
}
