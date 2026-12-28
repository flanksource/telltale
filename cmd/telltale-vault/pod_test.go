package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/cluster"
	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/service"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/kubefront"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/network"
)

// It runs the real services, without anything of AWS.
var _ = Describe("a vault that runs in a pod", func() {
	It("makes its keys, waits to be enrolled, and then does what people agree to", func() {
		ctx := context.Background()
		org, front := network.Start(ctx, "acme"), must(kubefront.New())
		DeferCleanup(front.Close)
		w := &world{directory: GinkgoT().TempDir(), network: org.Network, people: map[string]*person{}, processes: map[string]*process{}}
		target := httptest.NewTLSServer(http.HandlerFunc(func(out http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(out, "done") }))
		DeferCleanup(target.Close)
		org.Emulated.Web = string(certificate(target))
		w.write("network.yaml", w.network)
		mount := func(name, image string) cluster.API {
			GinkgoHelper()
			directory := w.path("mounted-" + name)
			Expect(os.Mkdir(directory, 0o700)).To(Succeed())
			return must(front.Run(kubefront.Pod{Pod: attest.Pod{Namespace: "vaults", ServiceAccount: name, Name: name + "-0"}, Images: []string{"ghcr.io/flanksource/telltale@" + image}}, directory))
		}
		image := "sha256:" + strings.Repeat("a4", 32)

		listen := address()
		settings := service.Vault{Identity: service.Identity{Name: "acme/pod", Network: w.path("network.yaml"), Directory: w.path("pod")}, Listener: service.Listener{Listen: listen}, Interval: "300ms",
			Pod: &service.Pod{URL: "http://" + listen, Keys: w.path("keys"), API: mount("vault", image)}}
		// Whatever looked for an AWS configuration would fail.
		w.start("serve", "pod", settings, "AWS_PROFILE=nobody-has-this")
		Eventually(w.processes["pod"].said, patience, "100ms").Should(ContainSubstring("administrators enrol this member"))

		describe := exec.Command(must(os.Executable()), "member", w.processes["pod"].settings)
		describe.Env = append(os.Environ(), runCommand+"=1")
		var member vault.Member
		Expect(yaml.UnmarshalStrict(must(describe.Output()), &member)).To(Succeed())
		Expect(member.Kubernetes).To(Equal(&vault.Kubernetes{Cluster: front.Cluster(), Namespace: "vaults", ServiceAccount: "vault"}))
		Expect(must(client.Enrol(org.Admin, member)).Record(ctx, org.Admin)).To(Succeed())
		Eventually(w.processes["pod"].said, patience, "100ms").Should(ContainSubstring("this vault is enrolled"))

		key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
		watcher := must(client.Enrol(org.Admin, vault.Member{Organization: "acme", Name: "watcher", Role: vault.RoleObserver, SignKey: must(vault.Point(key.Public()))}))
		Expect(watcher.Record(ctx, org.Admin)).To(Succeed())
		front.Allow("vaults", "watcher")
		w.start("observe", "watcher", service.Observer{Identity: service.Identity{Name: "acme/watcher", Key: w.writeKey("watcher", key), Member: w.write("watcher.member", must(json.Marshal(watcher.Signed))), Network: w.path("network.yaml"), Directory: w.path("watcher")},
			Interval: "500ms", Clusters: map[string]cluster.API{"acme/pod": mount("watcher", image)}}, "AWS_PROFILE=nobody-has-this")

		alice, share := org.Device(ctx, "alice", "alice")
		p := &policy.VaultPolicy{ObjectMeta: metav1.ObjectMeta{Name: "calls"}, Spec: policy.Spec{Revision: 1, Organizations: []string{"acme"}, Secrets: []string{"api-key"}, AcceptSingleProvider: true, Vaults: "cluster",
			Groups:     []policy.Group{{Name: "people", Need: 1, Members: []string{"alice"}}, {Name: "vaults", Need: 1, Members: []string{"pod"}}},
			Trust:      []policy.Trust{{Name: "cluster", Platform: policy.Kubernetes, Checks: policy.InCluster, Measurements: []policy.Measurement{{Release: "v1", Image: image}}, Observers: policy.Observers{Need: 1}, MaxAge: "10m"}},
			Executors:  policy.Executors{Trust: "cluster", Members: []string{"pod"}},
			Operations: []policy.Operation{{Name: "call", Kind: policy.Call, HTTP: &policy.HTTP{URL: target.URL, Header: "X-Key"}, Policy: `@id("all") permit (principal, action, resource);`}}}}
		draft := must(client.Apply(ctx, org.Admin, p))
		Expect(vault.Cautions(&draft.Signed)).To(ContainElement(ContainSubstring("Whoever administers that cluster could read a secret while they use it")))
		Expect(draft.Record(ctx, org.Admin)).To(Succeed())
		Expect(must(client.Put(ctx, org.Admin, "api-key", []byte("s3cret"))).Record(ctx, org.Admin)).To(Succeed())

		asked := must(client.Ask(ctx, org.Admin, client.Wish{Secret: "api-key", Operation: "call", Input: map[string]any{"method": "GET", "path": "/"}, Reason: "a test"}))
		Eventually(func() error { return client.Approve(ctx, alice, http.DefaultClient, share, asked.ID) }, patience, "200ms").Should(Succeed())
		Eventually(func() (string, error) { text, err := client.Result(ctx, org.Admin, asked); return string(text), err }, patience, "200ms").Should(MatchJSON(`{"status":200,"body":"done"}`))

		// Neither a key, a token nor the secret is in what they said.
		Expect(w.stop("pod") + w.stop("watcher")).NotTo(Or(ContainSubstring("PRIVATE KEY"), ContainSubstring("eyJ"), ContainSubstring("s3cret")))
	})
})

func certificate(server *httptest.Server) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
}
