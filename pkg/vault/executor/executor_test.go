package executor_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/executor"
	"github.com/flanksource/telltale/pkg/vault/holder"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/platform/nitro"
	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/awsfront"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/awsfront/memory"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/kubefront"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/network"
)

const (
	account  = "111122223333"
	access   = "ASIAVAULT0000000001"
	instance = "i-0123456789abcdef0"
	self     = "acme/cloud"
)

var release = map[string]string{"4": strings.Repeat("a4", 48), "12": strings.Repeat("c2", 48)}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

// device is the front's hypervisor for the vault's machine.
type device string

func (d device) Attest(_ context.Context, claims attest.Claims) ([]byte, error) {
	body, err := json.Marshal(claims)
	if err != nil {
		return nil, err
	}
	response, err := http.Post(string(d)+"/front/attest?machine="+instance, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	return io.ReadAll(response.Body)
}

// wire is between the vault and its ledger. It can lose what the vault states,
// before it arrives or only the answer.
type wire struct {
	before, after func(kind vault.Kind) error
}

func (w *wire) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodPost {
		return http.DefaultTransport.RoundTrip(r)
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var entry ledger.Entry
	var signed vault.Signed
	if err := errors.Join(json.Unmarshal(body, &entry), json.Unmarshal(entry.Content, &signed)); err != nil {
		return nil, err
	}
	statement, err := signed.Statement()
	if err != nil {
		return nil, err
	}
	if w.before != nil {
		if err := w.before(statement.Kind); err != nil {
			return nil, err
		}
	}
	response, err := http.DefaultTransport.RoundTrip(r)
	if err == nil && w.after != nil {
		if lost := w.after(statement.Kind); lost != nil {
			return nil, errors.Join(lost, response.Body.Close())
		}
	}
	return response, err
}

type person struct {
	node  *vault.Node
	share *ecdh.PrivateKey
}

// scene is one organization with a cloud vault, and people with devices.
type scene struct {
	ctx       context.Context
	org       *network.Organization
	front     *awsfront.Front
	wire      *wire
	server    *httptest.Server
	vault     *executor.Vault
	key       *ecdsa.PrivateKey
	member    *vault.Signed
	directory string
	people    map[string]person
	// calls is how often the operation was done.
	calls atomic.Int32
}

func newScene(groups ...policy.Group) *scene {
	GinkgoHelper()
	ctx := context.Background()
	upstream := httptest.NewServer(memory.New())
	DeferCleanup(upstream.Close)
	s := &scene{ctx: ctx, org: network.Start(ctx, "acme"), front: must(awsfront.New(upstream.URL)), wire: &wire{}, people: map[string]person{}, directory: GinkgoT().TempDir()}
	DeferCleanup(s.front.Close)
	s.org.Emulated.Nitro = string(s.front.Nitro.PEM())
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.vault.ServeHTTP(w, r) }))
	DeferCleanup(s.server.Close)
	for name, who := range map[string]string{"alice-1": "alice", "alice-2": "alice", "bob": "bob", "carol": "carol"} {
		node, share := s.org.Device(ctx, name, who)
		s.people[name] = person{node: node, share: share}
	}
	s.enrol()
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.calls.Add(1)
		_, _ = io.WriteString(w, "done")
	}))
	DeferCleanup(target.Close)
	s.start()
	s.vault.Outside = target.Client()
	s.apply(target.URL, groups)
	secret := must(client.Put(ctx, s.org.Admin, "api-key", []byte("s3cret")))
	Expect(secret.Record(ctx, s.org.Admin)).To(Succeed())
	return s
}

func (s *scene) record(member vault.Member) *vault.Signed {
	GinkgoHelper()
	draft := must(client.Enrol(s.org.Admin, member))
	Expect(draft.Record(s.ctx, s.org.Admin)).To(Succeed())
	return &draft.Signed
}

func (s *scene) enrol() {
	GinkgoHelper()
	role := "arn:aws:iam::" + account + ":role/vault"
	s.front.Launch(awsfront.Machine{ID: instance, Account: account, Role: role, PCRs: release}, access)
	allowed := string(must(json.Marshal(map[string]any{"Statement": []any{map[string]any{"Effect": "Allow", "Principal": map[string]string{"AWS": role}, "Action": "kms:DeriveSharedSecret"}}})))
	keys := kms.NewFromConfig(s.front.Config(account))
	key := *must(keys.CreateKey(s.ctx, &kms.CreateKeyInput{KeyUsage: kmstypes.KeyUsageTypeKeyAgreement, KeySpec: kmstypes.KeySpecEccNistP256, Policy: &allowed})).KeyMetadata.Arn
	arn := func(rest string) string { return "arn:aws:" + strings.Replace(rest, "::", "::"+account+":", 1) }
	s.key = must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	s.member = s.record(vault.Member{Organization: "acme", Name: "cloud", Role: vault.RoleVault, URL: s.server.URL, SignKey: must(vault.Point(s.key.Public())), ShareKey: must(attest.ReadKMSKey(s.ctx, keys, key)).Bytes(),
		AWS: &vault.AWS{Account: account, Region: awsfront.Region, Issuer: s.front.Issuer, Role: role, ObserverRole: arn("iam::role/observer"), Key: key, Trail: arn("cloudtrail::trail/vault"), Bucket: "logs", Canaries: []string{arn("secretsmanager::secret:canary-AbCdEf")}, Probe: arn("secretsmanager::secret:probe-AbCdEf")}})
}

// start runs the vault as a new process, which has only its ledgers.
func (s *scene) start() {
	GinkgoHelper()
	config := s.front.Config(account)
	config.Credentials = credentials.NewStaticCredentialsProvider(access, "test", "")
	config.Retryer = func() aws.Retryer { return aws.NopRetryer{} }
	node := must(vault.NewNode(vault.NodeOptions{Network: s.org.Network, Signer: vault.Signer{Name: self, Key: s.key}, Member: s.member, Directory: s.directory, Client: &http.Client{Transport: s.wire}}))
	next := &executor.Vault{Node: node, Platform: nitro.Platform{Machine: device(s.front.URL), Config: config}, HTTP: http.DefaultClient, Log: slog.New(slog.NewTextHandler(GinkgoWriter, nil))}
	if s.vault != nil {
		next.Outside = s.vault.Outside
	}
	s.vault = next
}

// apply puts a policy in force, and has an observer vouch for the vault.
func (s *scene) apply(url string, groups []policy.Group) {
	GinkgoHelper()
	p := policy.VaultPolicy{ObjectMeta: metav1.ObjectMeta{Name: "calls"}, Spec: policy.Spec{Revision: 1, Organizations: []string{"acme"}, Secrets: []string{"api-key"}, Groups: groups, AcceptSingleProvider: true, Vaults: "cloud",
		Trust:      []policy.Trust{{Name: "cloud", Checks: []string{policy.CheckIdentity, policy.CheckMeasurements}, Measurements: []policy.Measurement{{Release: "v1", PCRs: release}}, Observers: policy.Observers{Need: 1}, MaxAge: "10m"}},
		Executors:  policy.Executors{Trust: "cloud", Members: []string{"cloud"}},
		Operations: []policy.Operation{{Name: "call", Kind: policy.Call, HTTP: &policy.HTTP{URL: url, Header: "X-Key"}, Policy: `@id("all") permit (principal, action, resource);`}}}}
	s.force(p, "watcher")
}

// force puts any policy in force that has the trust cloud, with an observer of its own.
func (s *scene) force(p policy.VaultPolicy, observer string) {
	GinkgoHelper()
	draft := must(client.Apply(s.ctx, s.org.Admin, &p))
	Expect(draft.Record(s.ctx, s.org.Admin)).To(Succeed())

	key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	watcher := s.record(vault.Member{Organization: "acme", Name: observer, Role: vault.RoleObserver, SignKey: must(vault.Point(key.Public()))})
	node := must(vault.NewNode(vault.NodeOptions{Network: s.org.Network, Signer: vault.Signer{Name: "acme/" + observer, Key: key}, Member: watcher, Directory: GinkgoT().TempDir()}))
	state := must(node.Sync(s.ctx))
	must(node.State(s.ctx, vault.KindObservation, []string{"acme"}, vault.Observation{Vault: self, Member: state.Members[self].Digest, Policy: must(p.Digest()), Trust: "cloud", Instance: instance,
		Checks: map[string]string{policy.CheckIdentity: "", policy.CheckMeasurements: ""}, Heads: must(node.Heads())}))
}

// ask requests the operation, and has the vault offer to do it.
func (s *scene) ask() *client.Asked {
	GinkgoHelper()
	asked := must(client.Ask(s.ctx, s.org.Admin, client.Wish{Secret: "api-key", Operation: "call", Input: map[string]any{"method": "POST", "path": "/pay"}, Reason: "a payment"}))
	Expect(s.vault.Step(s.ctx)).To(Succeed())
	return asked
}

func (s *scene) approve(asked *client.Asked, names ...string) {
	GinkgoHelper()
	for _, name := range names {
		Expect(client.Approve(s.ctx, s.people[name].node, http.DefaultClient, s.people[name].share, asked.ID)).To(Succeed(), name)
	}
}

func (s *scene) result(asked *client.Asked) (string, error) {
	text, err := client.Result(s.ctx, s.org.Admin, asked)
	return string(text), err
}

const done = `{"status":200,"body":"done"}`

func (s *scene) send(share holder.Share) int {
	GinkgoHelper()
	response := must(http.Post(s.server.URL+"/v1/shares", "application/json", bytes.NewReader(must(json.Marshal(share)))))
	defer func() { _ = response.Body.Close() }()
	return response.StatusCode
}

var _ = Describe("a vault that does operations", func() {
	people := func(need int, members ...string) policy.Group {
		return policy.Group{Name: "people", Need: need, Members: members}
	}

	It("counts two devices of one person once", func() {
		s := newScene(people(3, "alice-1", "alice-2", "bob", "carol"))
		asked := s.ask()
		s.approve(asked, "alice-1", "alice-2", "bob")
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(s.calls.Load()).To(BeZero())
		s.approve(asked, "carol")
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(s.result(asked)).To(MatchJSON(done))
	})

	It("gets no share for the token of a cluster when the policy wants a measured machine", func() {
		s := newScene(people(2, "alice-1", "bob"))
		asked := must(client.Ask(s.ctx, s.org.Admin, client.Wish{Secret: "api-key", Operation: "call", Input: map[string]any{"method": "POST", "path": "/pay"}, Reason: "a payment"}))
		front := must(kubefront.New())
		DeferCleanup(front.Close)
		key := must(ecdh.P256().GenerateKey(rand.Reader)).PublicKey().Bytes()
		claim := vault.OfferData(asked.ID, key, must(vault.Point(s.key.Public())))
		token := front.Sign(kubefront.Token{Pod: attest.Pod{Namespace: "vaults", ServiceAccount: "vault", Name: "vault-0", UID: instance}, Audiences: []string{vault.ClusterAudience(claim)}, Until: time.Now().Add(time.Hour)})
		must(s.vault.Node.State(s.ctx, vault.KindOffer, []string{"acme"}, vault.Offer{Request: asked.ID, Key: key, Document: []byte(token)}))
		Expect(client.Approve(s.ctx, s.people["bob"].node, http.DefaultClient, s.people["bob"].share, asked.ID)).To(MatchError(ContainSubstring("the attestation document: ")))
	})

	It("records no refusal for what can go right the next time", func() {
		s := newScene(people(1, "alice-1", "bob"), policy.Group{Name: "clouds", Need: 1, Members: []string{"cloud"}})
		asked := s.ask()
		s.approve(asked, "bob")
		s.front.Throttle("kms:DeriveSharedSecret", true)
		Expect(s.vault.Step(s.ctx)).To(MatchError(ContainSubstring("ThrottlingException")))
		s.front.Throttle("kms:DeriveSharedSecret", false)
		s.wire.before = func(vault.Kind) error { return errors.New("the network is away") }
		Expect(s.vault.Step(s.ctx)).To(MatchError(ContainSubstring("the network is away")))
		s.wire.before = nil
		Expect(must(s.org.Admin.Sync(s.ctx)).Refusals).To(BeEmpty())
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(s.result(asked)).To(MatchJSON(done))
	})

	It("takes only the share that a holder recorded, and keeps it", func() {
		s := newScene(people(2, "alice-1", "bob"))
		asked := s.ask()
		c := must(client.Find(s.ctx, s.people["bob"].node, asked.ID))
		offer := c.Offers()[0]
		junk := func(name string) holder.Share {
			return holder.Share{Offer: offer, Released: envelope.Released{Holder: name, Sealed: []byte(rand.Text())}}
		}
		Expect(s.send(holder.Share{Offer: "another", Released: junk("bob").Released})).To(Equal(http.StatusNotFound))
		Expect(s.send(junk("carol"))).To(Equal(http.StatusForbidden))
		Expect(s.send(junk("bob"))).To(Equal(http.StatusForbidden))
		large := junk("bob")
		large.Released.Sealed = make([]byte, 1<<18)
		Expect(s.send(large)).To(Equal(http.StatusBadRequest))

		s.approve(asked, "bob")
		Expect(s.send(junk("bob"))).To(Equal(http.StatusForbidden))
		s.approve(asked, "alice-1")
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(s.result(asked)).To(MatchJSON(done))
	})

	It("does nothing when it cannot tell whether its use was recorded, and says so", func() {
		s := newScene(people(2, "alice-1", "bob"))
		asked := s.ask()
		s.approve(asked, "alice-1", "bob")
		s.wire.after = func(kind vault.Kind) error {
			if kind == vault.KindUse {
				return errors.New("too few witnesses cosigned the ledger")
			}
			return nil
		}
		Expect(s.vault.Step(s.ctx)).To(MatchError(ContainSubstring("too few witnesses")))
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		_, err := s.result(asked)
		Expect(err).To(MatchError(ContainSubstring("so it was not done")))
		Expect(s.calls.Load()).To(BeZero())
	})

	It("does an operation once, and gives its result as soon as the ledger takes it", func() {
		s := newScene(people(2, "alice-1", "bob"))
		asked := s.ask()
		s.approve(asked, "alice-1", "bob")
		s.wire.before = func(kind vault.Kind) error {
			if kind == vault.KindResult {
				return errors.New("the network is away")
			}
			return nil
		}
		Expect(s.vault.Step(s.ctx)).To(MatchError(ContainSubstring("the network is away")))
		Expect(s.vault.Step(s.ctx)).To(MatchError(ContainSubstring("the network is away")))
		s.wire.before = nil
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(s.result(asked)).To(MatchJSON(done))
		Expect(s.calls.Load()).To(Equal(int32(1)))
	})

	It("says that it does not know, when it stopped before it gave a result", func() {
		s := newScene(people(2, "alice-1", "bob"))
		asked := s.ask()
		s.approve(asked, "alice-1", "bob")
		s.wire.before = func(kind vault.Kind) error {
			if kind == vault.KindResult {
				return errors.New("the network is away")
			}
			return nil
		}
		Expect(s.vault.Step(s.ctx)).NotTo(Succeed())
		s.wire.before = nil
		s.start()
		// Another process of this vault could still be at it.
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		_, err := s.result(asked)
		Expect(err).To(MatchError(client.ErrNoResult))
		s.vault.Node.Now = func() time.Time { return time.Now().Add(3 * time.Minute) }
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		_, err = s.result(asked)
		Expect(err).To(MatchError(ContainSubstring("it may have been done")))
		Expect(s.calls.Load()).To(Equal(int32(1)))
	})

	It("leaves an operation to another process of itself that was first", func() {
		s := newScene(people(2, "alice-1", "bob"))
		asked := s.ask()
		s.approve(asked, "alice-1", "bob")
		twin := must(vault.NewNode(vault.NodeOptions{Network: s.org.Network, Signer: s.vault.Node.Signer, Member: s.member, Directory: GinkgoT().TempDir()}))
		s.wire.before = func(kind vault.Kind) error {
			if kind != vault.KindUse {
				return nil
			}
			offer, err := twin.State(s.ctx, vault.KindOffer, []string{"acme"}, vault.Offer{Request: asked.ID})
			if err != nil {
				return err
			}
			_, err = twin.State(s.ctx, vault.KindUse, []string{"acme"}, vault.Use{Request: asked.ID, Offer: offer.ID()})
			return err
		}
		Expect(s.vault.Step(s.ctx)).To(Succeed())
		Expect(s.calls.Load()).To(BeZero())
	})
})
