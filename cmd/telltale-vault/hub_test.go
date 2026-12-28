package main

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/notify"
	"github.com/flanksource/telltale/pkg/vault/hub/remote"
)

// phones is what an imitation of Apple's service showed, by the device's name.
type phones struct {
	mu     sync.Mutex
	tokens map[string]string
	shown  map[string][]string
}

func (p *phones) Send(_ context.Context, address string, e notify.Event) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	name := p.tokens[address]
	p.shown[name] = append(p.shown[name], e.Key())
	return nil
}

func (p *phones) of(name string) func() []string {
	return func() []string {
		p.mu.Lock()
		defer p.mu.Unlock()
		return append([]string{}, p.shown[name]...)
	}
}

// hubSpecs have both organizations use one hub, beside vaults and observers that
// run as they would in AWS.
func hubSpecs(ctx context.Context, the func() *world) {
	var (
		w      *world
		apple  *phones
		server *httptest.Server
	)
	at := func(name string) remote.Hub {
		return remote.Hub{URL: server.URL, HTTP: http.DefaultClient, Node: w.people[name].node}
	}
	BeforeAll(func() {
		w, apple = the(), &phones{tokens: map[string]string{}, shown: map[string][]string{}}
		var admitted []string
		for _, o := range w.network.Organizations {
			admitted = append(admitted, o.Ledger.Genesis)
		}
		directory := filepath.Join(w.directory, "hub")
		Expect(os.Mkdir(directory, 0o700)).To(Succeed())
		h := must(hub.New(ctx, hub.Options{Directory: directory, Key: keeper.NewLocal([32]byte{3}), Organizations: admitted, Client: &http.Client{Timeout: 10 * time.Second}, Push: apple, Interval: 500 * time.Millisecond}))
		server = httptest.NewServer(h)
		running, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); h.Run(running) }()
		DeferCleanup(func() { server.Close(); stop(); <-done; Expect(h.Close()).To(Succeed()) })
		for _, organization := range []string{"acme", "partner"} {
			w.enrol(ctx, *must(at(organization + "/admin-1").Connect(ctx)))
		}
		for i, name := range []string{"acme/alice-iphone", "acme/alice-mac", "partner/carol-iphone"} {
			token := strings.Repeat(string(rune('a'+i)), 64)
			apple.tokens[token] = name
			Eventually(func() error { return at(name).Address(ctx, token) }, patience, "200ms").Should(Succeed(), name)
		}
	})

	// signs has an administrator add their signature to what waits.
	signs := func(name, id string) *remote.Outcome {
		GinkgoHelper()
		var signed *vault.Signed
		// The hub reads the ledgers of each organization by itself, and may be behind.
		Eventually(func() (err error) { signed, err = at(name).Find(ctx, id); return err }, patience, "200ms").Should(Succeed(), name)
		Expect(signed.Sign(w.people[name].node.Signer)).To(Succeed())
		return must(at(name).Finish(ctx, signed))
	}

	It("passes a policy and a secret between the administrators of both, and records each once enough signed", func() {
		p := *w.document
		p.Name, p.Spec.Secrets = "hub-deploy", []string{"hub-key"}
		d := must(client.Apply(ctx, w.people["acme/admin-1"].node, &p))
		waits := must(at("acme/admin-1").Finish(ctx, &d.Signed))
		Expect(waits.Waits).To(ContainSubstring("1 of the 2 administrators that acme needs"))
		Expect(signs("acme/admin-2", waits.ID).Waits).To(ContainSubstring("0 of the 1 administrators that partner needs"))
		theirs := signs("partner/admin-1", waits.ID)
		Expect(theirs.Waits).To(ContainSubstring("acme has to record it"), "the partner cannot add to Acme's ledger")
		Expect((&client.Draft{Signed: *must(at("acme/admin-1").Find(ctx, waits.ID))}).Record(ctx, w.people["acme/admin-1"].node)).To(Succeed())

		sealed := must(client.Put(ctx, w.people["acme/admin-1"].node, "hub-key", w.app))
		put := must(at("acme/admin-1").Finish(ctx, &sealed.Signed))
		_, err := at("partner/admin-1").Find(ctx, put.ID)
		Expect(err).To(MatchError(ContainSubstring("no draft that waits")), "Acme puts its own secret")
		Expect(signs("acme/admin-2", put.ID).Waits).To(BeEmpty())
	})

	It("shows a request to those who can agree to it, once, and to nobody who did", func() {
		asked := must(client.Ask(ctx, w.people["acme/deploy-job"].node, client.Wish{Secret: "hub-key", Operation: "github-token", Input: map[string]any{"repository": "deploy"}, Reason: "deploy v2"}))
		approve := "approve " + asked.ID
		for _, name := range []string{"acme/alice-iphone", "partner/carol-iphone"} {
			Eventually(apple.of(name), patience, "200ms").Should(ContainElement(approve), name)
		}
		for _, name := range []string{"acme/alice-iphone", "partner/carol-iphone"} {
			p := w.people[name]
			Eventually(func() error { return client.Approve(ctx, p.node, http.DefaultClient, p.share, asked.ID) }, patience, "500ms").Should(Succeed(), name)
		}
		must(client.Wait(ctx, w.people["acme/deploy-job"].node, asked, patience))
		Consistently(apple.of("acme/alice-iphone"), "2s", "500ms").Should(HaveExactElements(approve))
	})

	It("cannot approve, refuse or state anything itself", func() {
		state := must(w.people["acme/admin-1"].node.Sync(ctx))
		Expect(state.Members["acme/hub"].Role).To(Equal(vault.RoleHub))
		for _, r := range state.Refusals {
			Expect(r.By).NotTo(HaveSuffix("/hub"))
		}
	})

	It("tells everybody of a tripped canary, and passes its end between both organizations", func() {
		c := w.clouds["acme/acme-aws-2"]
		must(secretsmanager.NewFromConfig(w.front.Config(c.Account)).GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &c.Canaries[0]}))
		for _, name := range []string{"acme/alice-iphone", "acme/alice-mac", "partner/carol-iphone"} {
			Eventually(apple.of(name), patience, "200ms").Should(ContainElement(HavePrefix("canary ")), name)
		}
		admin := w.people["acme/admin-1"].node
		var trips map[string]*vault.Record[vault.Trip]
		// Each organization has an observer, which records it for itself.
		Eventually(func() (map[string]*vault.Record[vault.Trip], error) {
			state, err := admin.Sync(ctx)
			if err != nil {
				return nil, err
			}
			trips = maps.Clone(state.Trips)
			return trips, nil
		}, patience, "500ms").Should(HaveLen(2))
		for trip := range trips {
			d := must(client.Clear(ctx, admin, trip, "it was a test"))
			waits := must(at("acme/admin-1").Finish(ctx, &d.Signed))
			Expect(signs("partner/admin-1", waits.ID).Waits).To(ContainSubstring("1 of the 2 administrators that acme needs"))
			Expect(signs("acme/admin-2", waits.ID).Waits).To(BeEmpty())
		}
		var ignored []string
		Eventually(func() (map[string]*vault.Record[vault.Trip], error) {
			state, err := admin.Sync(ctx)
			if err != nil {
				return nil, err
			}
			ignored = state.Ignored
			return state.Trips, nil
		}, patience, "500ms").Should(BeEmpty(), func() string { return "ignored: " + strings.Join(ignored, "\n") })
	})
}
