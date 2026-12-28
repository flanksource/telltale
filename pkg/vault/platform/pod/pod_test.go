package pod_test

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/cluster"
	"github.com/flanksource/telltale/pkg/vault/executor"
	"github.com/flanksource/telltale/pkg/vault/observe"
	"github.com/flanksource/telltale/pkg/vault/platform/pod"
	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/kubefront"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/network"
)

func TestPod(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault in a pod")
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

const self = "acme/pod"

var (
	accepted = "sha256:" + strings.Repeat("a4", 32)
	unknown  = "sha256:" + strings.Repeat("b5", 32)
	release  = map[string]string{"4": strings.Repeat("a4", 48), "12": strings.Repeat("c2", 48)}
)

func image(digest string) string { return "ghcr.io/flanksource/telltale@" + digest }

// scene is an organization whose vault is a pod, with a person and an observer that
// may read the cluster's pods.
type scene struct {
	ctx      context.Context
	org      *network.Organization
	front    *kubefront.Front
	self     attest.Pod
	vault    *executor.Vault
	node     *vault.Node
	signKey  []byte
	watcher  *vault.Node
	observer *observe.Observer
	alice    *vault.Node
	share    *ecdh.PrivateKey
	document *policy.VaultPolicy
}

func newScene() *scene {
	GinkgoHelper()
	ctx := context.Background()
	s := &scene{ctx: ctx, org: network.Start(ctx, "acme"), front: must(kubefront.New())}
	DeferCleanup(s.front.Close)
	s.alice, s.share = s.org.Device(ctx, "alice", "alice")
	s.startVault()
	s.startObserver()
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Key") != "s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, "done")
	}))
	DeferCleanup(target.Close)
	s.vault.Outside = target.Client()
	s.document = &policy.VaultPolicy{ObjectMeta: metav1.ObjectMeta{Name: "calls"}, Spec: policy.Spec{Revision: 1, Organizations: []string{"acme"}, Secrets: []string{"api-key"}, AcceptSingleProvider: true, Vaults: "cluster",
		Groups: []policy.Group{{Name: "people", Need: 1, Members: []string{"alice"}}, {Name: "vaults", Need: 1, Members: []string{"pod"}}},
		Trust: []policy.Trust{
			{Name: "cluster", Platform: policy.Kubernetes, Checks: policy.InCluster, Measurements: []policy.Measurement{{Release: "v1", Image: accepted}}, Observers: policy.Observers{Need: 1}, MaxAge: "10m"},
			{Name: "machines", Checks: policy.InCluster, Measurements: []policy.Measurement{{Release: "v1", PCRs: release}}, Observers: policy.Observers{Need: 1}, MaxAge: "10m"},
		},
		Executors:  policy.Executors{Trust: "cluster", Members: []string{"pod"}},
		Operations: []policy.Operation{{Name: "call", Kind: policy.Call, HTTP: &policy.HTTP{URL: target.URL, Header: "X-Key"}, Policy: `@id("all") permit (principal, action, resource);`}}}}
	Expect(must(client.Apply(ctx, s.org.Admin, s.document)).Record(ctx, s.org.Admin)).To(Succeed())
	Expect(must(client.Put(ctx, s.org.Admin, "api-key", []byte("s3cret"))).Record(ctx, s.org.Admin)).To(Succeed())
	return s
}

func (s *scene) enrol(member vault.Member, key *ecdsa.PrivateKey) *vault.Node {
	GinkgoHelper()
	member.Organization, member.SignKey = "acme", must(vault.Point(key.Public()))
	draft := must(client.Enrol(s.org.Admin, member))
	Expect(draft.Record(s.ctx, s.org.Admin)).To(Succeed())
	return must(vault.NewNode(vault.NodeOptions{Network: s.org.Network, Signer: vault.Signer{Name: member.ID(), Key: key}, Member: &draft.Signed, Directory: GinkgoT().TempDir()}))
}

func (s *scene) startVault() {
	GinkgoHelper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.vault.ServeHTTP(w, r) }))
	DeferCleanup(server.Close)
	api := must(s.front.Run(kubefront.Pod{Pod: attest.Pod{Namespace: "vaults", ServiceAccount: "vault", Name: "vault-0"}, Images: []string{image(accepted)}}, GinkgoT().TempDir()))
	s.self = *must(api.Self())
	key, share := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)), must(ecdh.P256().GenerateKey(rand.Reader))
	s.node = s.enrol(vault.Member{Name: "pod", Role: vault.RoleVault, ShareKey: share.PublicKey().Bytes(), URL: server.URL, Kubernetes: &vault.Kubernetes{Cluster: *must(api.Public(s.ctx)), Namespace: "vaults", ServiceAccount: "vault"}}, key)
	s.signKey = must(vault.Point(key.Public()))
	s.vault = &executor.Vault{Node: s.node, Platform: pod.Platform{API: api, Self: s.self, Share: share}, HTTP: http.DefaultClient, Log: slog.New(slog.NewTextHandler(GinkgoWriter, nil))}
}

func (s *scene) startObserver() {
	GinkgoHelper()
	api := must(s.front.Run(kubefront.Pod{Pod: attest.Pod{Namespace: "vaults", ServiceAccount: "watcher", Name: "watcher-0"}}, GinkgoT().TempDir()))
	s.front.Allow("vaults", "watcher")
	s.watcher = s.enrol(vault.Member{Name: "watcher", Role: vault.RoleObserver}, must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)))
	s.observer = &observe.Observer{Node: s.watcher, HTTP: http.DefaultClient, Clusters: map[string]cluster.API{self: api}}
}

// observe looks at the vault for one trust.
func (s *scene) observe(trust string) *vault.Observation {
	GinkgoHelper()
	return must(s.observer.Observe(s.ctx, must(s.watcher.Sync(s.ctx)), observe.Task{Vault: self, Policy: must(s.document.Digest()), Trust: trust}))
}

func (s *scene) ask() *client.Asked {
	GinkgoHelper()
	return must(client.Ask(s.ctx, s.org.Admin, client.Wish{Secret: "api-key", Operation: "call", Input: map[string]any{"method": "GET", "path": "/"}, Reason: "a test"}))
}

func (s *scene) problem(id string) string {
	GinkgoHelper()
	return must(client.Show(s.ctx, s.alice, id)).Problem
}

// offer has the vault's own key state an offer, with evidence that somebody made up.
func (s *scene) offer(id string, evidence func(claim []byte) []byte) {
	GinkgoHelper()
	key := must(ecdh.P256().GenerateKey(rand.Reader)).PublicKey().Bytes()
	must(s.node.State(s.ctx, vault.KindOffer, []string{"acme"}, vault.Offer{Request: id, Key: key, Document: evidence(vault.OfferData(id, key, s.signKey))}))
}

var _ = Describe("a vault in a pod", func() {
	It("uses a secret once a person and its own share agree, and an observer saw what it runs", func() {
		s := newScene()
		Expect(observe.Tasks(must(s.watcher.Sync(s.ctx)))).To(Equal([]observe.Task{{Vault: self, Policy: must(s.document.Digest()), Trust: "cluster"}}))
		asked := s.ask()
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(s.problem(asked.ID)).To(ContainSubstring("not yet: acme/pod has 0 of 1 observations"))

		seen := s.observe("cluster")
		Expect(seen.Checks).To(Equal(map[string]string{policy.CheckIdentity: "", policy.CheckMeasurements: ""}))
		Expect(seen.Instance).To(Equal(s.self.UID))
		Expect(seen.Reported).To(Equal(&vault.Reported{By: "the API server of the pod's cluster, and nothing attests it", Images: []string{accepted}}))

		shown := must(client.Show(s.ctx, s.alice, asked.ID))
		Expect(shown.Problem).To(BeEmpty())
		Expect(shown.Cautions).To(ConsistOf(And(ContainSubstring("acme/pod is a pod in the Kubernetes cluster"), ContainSubstring("Whoever administers that cluster, its nodes or its volumes could use its shares"))))
		Expect(client.Approve(s.ctx, s.alice, http.DefaultClient, s.share, asked.ID)).To(Succeed())
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(client.Result(s.ctx, s.org.Admin, asked)).To(MatchJSON(`{"status":200,"body":"done"}`))
	})

	DescribeTable("gets no share for evidence that is", func(want string, change func(s *scene, token *kubefront.Token)) {
		s := newScene()
		s.observe("cluster")
		asked := s.ask()
		s.offer(asked.ID, func(claim []byte) []byte {
			token := kubefront.Token{Pod: s.self, Audiences: []string{vault.ClusterAudience(claim)}, Until: time.Now().Add(time.Hour)}
			change(s, &token)
			return []byte(s.front.Sign(token))
		})
		if want == "" {
			Expect(s.problem(asked.ID)).To(BeEmpty())
			return
		}
		Expect(s.problem(asked.ID)).To(ContainSubstring(want))
		Expect(client.Approve(s.ctx, s.alice, http.DefaultClient, s.share, asked.ID)).To(MatchError(ContainSubstring(want)))
		Expect(must(s.alice.Sync(s.ctx)).Releases).To(BeEmpty())
	},
		// Without a change it is good, so each of the others is refused for its own reason.
		Entry("good, which it does get one for", "", func(*scene, *kubefront.Token) {}),
		Entry("of another offer", "invalid audience", func(s *scene, t *kubefront.Token) {
			t.Audiences = []string{vault.ClusterAudience(vault.OfferData("another", nil, s.signKey))}
		}),
		Entry("of a proof for an observer", "invalid audience", func(s *scene, t *kubefront.Token) {
			t.Audiences = []string{vault.ClusterAudience(vault.ProofData(vault.Challenge{Vault: self}, "", s.signKey))}
		}),
		Entry("for the API server as well", "for other uses as well", func(_ *scene, t *kubefront.Token) { t.Audiences = append(t.Audiences, kubefront.Issuer) }),
		Entry("of another pod", "it is of pod ", func(_ *scene, t *kubefront.Token) { t.Name, t.UID = "vault-1", "another" }),
		Entry("of no pod", "not bound to a pod", func(_ *scene, t *kubefront.Token) { t.UID = "" }),
		Entry("of another namespace", "service account elsewhere/vault, not vaults/vault", func(_ *scene, t *kubefront.Token) { t.Namespace = "elsewhere" }),
		Entry("of another service account", "service account vaults/default, not vaults/vault", func(_ *scene, t *kubefront.Token) { t.ServiceAccount = "default" }),
		Entry("of another issuer", "invalid issuer", func(_ *scene, t *kubefront.Token) { t.Issuer = "https://issuer.example" }),
		Entry("of another cluster with the same issuer", "signature is invalid", func(s *scene, _ *kubefront.Token) { s.front = must(kubefront.New()) }),
		Entry("over", "token is expired", func(_ *scene, t *kubefront.Token) {
			t.At, t.Until = time.Now().Add(-4*time.Minute), time.Now().Add(-time.Minute)
		}),
		Entry("from before the request", "the token of the cluster is of ", func(_ *scene, t *kubefront.Token) { t.At = time.Now().Add(-10 * time.Minute) }),
	)

	It("gets no share for what the hypervisor of AWS signs, nor by a trust for AWS", func() {
		s := newScene()
		s.observe("cluster")
		nitro := must(authority.New("nitro"))
		s.org.Emulated.Nitro = string(nitro.PEM())
		asked := s.ask()
		s.offer(asked.ID, func(claim []byte) []byte {
			return must(nitro.Nitro(attest.Document{ModuleID: "i-0123456789abcdef0-tpm0123456789abcdef", At: time.Now(), PCRs: release, UserData: claim}))
		})
		Expect(s.problem(asked.ID)).To(ContainSubstring("the token of the cluster: token is malformed"))

		c := must(client.Find(s.ctx, s.alice, asked.ID))
		Expect(c.Trusted(s.ctx, c.State.Members[self], s.document.FindTrust("machines"), "")).To(MatchError("acme/pod runs on kubernetes, and trust machines is for aws-nitro"))
		Expect(s.observe("machines").Checks).To(HaveKeyWithValue(policy.CheckIdentity, "the vault runs on kubernetes, and the trust is for aws-nitro"))
	})

	DescribeTable("gets no share when nobody saw it run an accepted image", func(want string, look func(s *scene)) {
		s := newScene()
		look(s)
		asked := s.ask()
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(s.problem(asked.ID)).To(ContainSubstring(want))
	},
		Entry("since it runs another", "runs "+unknown+", which the policy does not accept", func(s *scene) { s.front.Change("vaults", "vault-0", image(unknown)); s.observe("cluster") }),
		Entry("since another container is beside it", "runs "+unknown+", which the policy does not accept", func(s *scene) {
			s.front.Change("vaults", "vault-0", image(accepted), image(unknown))
			s.observe("cluster")
		}),
		Entry("since the image has no digest of a registry", "does not say by its digest", func(s *scene) { s.front.Change("vaults", "vault-0", accepted); s.observe("cluster") }),
		Entry("since the observer may not ask the cluster", "no access to the cluster", func(s *scene) { s.observer.Clusters = nil; s.observe("cluster") }),
		Entry("since the observer does not say what it saw", "nobody saw what the pod runs", func(s *scene) { s.vouch(time.Now(), nil) }),
		Entry("since that was too long ago", "and may be 10m old", func(s *scene) { s.vouch(time.Now().Add(-11*time.Minute), []string{accepted}) }),
	)
})

// vouch records an observation as the observer's key would sign it.
func (s *scene) vouch(at time.Time, images []string) {
	GinkgoHelper()
	state := must(s.watcher.Sync(s.ctx))
	seen := vault.Observation{Vault: self, Member: state.Members[self].Digest, Policy: must(s.document.Digest()), Trust: "cluster", Checks: map[string]string{policy.CheckIdentity: "", policy.CheckMeasurements: ""}, Instance: s.self.UID, Heads: must(s.watcher.Heads())}
	if images != nil {
		seen.Reported = &vault.Reported{By: vault.ByCluster, Images: images}
	}
	signed := must(vault.NewSigned(vault.KindObservation, s.watcher.Origin(), at, nil, seen))
	Expect(signed.Sign(s.watcher.Signer)).To(Succeed())
	Expect(s.watcher.Record(s.ctx, signed)).To(Succeed())
}
