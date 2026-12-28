package accessgrants_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/accessgrants"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/hub/remote"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/network"
)

func TestAccessGrants(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault and access grants")
}

var _ = Describe("a device as the broker's second factor", func() {
	ctx := context.Background()
	grant := broker.Grant{ID: "grant-1", Policy: "engineers", Role: "production", Reason: "an outage"}
	person := func(s broker.Step) (string, string) { return s.Caller.Provider, s.Caller.Subject }
	alice := &identity.Caller{Provider: "acme", Subject: "alice"}

	It("counts for its own person, action and grant, until it is suspended", func() {
		o := network.Start(ctx, "acme")
		device, _ := o.Device(ctx, "alice-iphone", "alice")
		answer, err := accessgrants.Answer(device, broker.ActionConfirm, grant)
		Expect(err).NotTo(HaveOccurred())
		verify := accessgrants.Verify(o.Admin, person)
		step := broker.Step{Action: broker.ActionConfirm, Grant: grant, Caller: alice, Answer: answer}
		Expect(verify(ctx, step)).To(Succeed())

		bob := step
		bob.Caller = &identity.Caller{Provider: "acme", Subject: "bob"}
		Expect(verify(ctx, bob)).To(MatchError(ContainSubstring("not a device of theirs")))
		namesake := step
		namesake.Caller = &identity.Caller{Provider: "partner", Subject: "alice"}
		Expect(verify(ctx, namesake)).To(MatchError(ContainSubstring("not a device of theirs")), "another organization's alice")
		approve := step
		approve.Action = "access:approve"
		Expect(verify(ctx, approve)).To(MatchError(ContainSubstring("to something else")))
		other := step
		other.Grant.ID = "grant-2"
		Expect(verify(ctx, other)).To(MatchError(ContainSubstring("to something else")))

		own, err := accessgrants.Answer(o.Admin, broker.ActionConfirm, grant)
		Expect(err).NotTo(HaveOccurred())
		admin := step
		admin.Answer = own
		Expect(verify(ctx, admin)).To(MatchError(ContainSubstring("acme/admin is not a device")))

		device.Now = func() time.Time { return time.Now().Add(-6 * time.Minute) }
		old := step
		old.Answer, err = accessgrants.Answer(device, broker.ActionConfirm, grant)
		Expect(err).NotTo(HaveOccurred())
		Expect(verify(ctx, old)).To(MatchError(ContainSubstring("the answer is not of now")))

		device.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
		early := step
		early.Answer, err = accessgrants.Answer(device, broker.ActionConfirm, grant)
		Expect(err).NotTo(HaveOccurred())
		Expect(verify(ctx, early)).To(MatchError(ContainSubstring("the answer is not of now")), "it would count for longer")

		Expect(client.Suspend(ctx, o.Admin, "acme/alice-iphone", "lost")).To(Succeed())
		Expect(verify(ctx, step)).To(MatchError(ContainSubstring("is suspended: lost")))
	})

	It("has the hub tell people, with nothing but the grant's ID", func() {
		o := network.Start(ctx, "acme")
		var got vault.Signed
		status := http.StatusOK
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&got)
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{}`))
		}))
		DeferCleanup(server.Close)
		who := []string{"alice"}
		alert := accessgrants.Alert(remote.Hub{URL: server.URL, HTTP: server.Client(), Node: o.Admin}, func(broker.Grant) []string { return who })
		Expect(alert(ctx, grant)).To(Succeed())
		statement, err := got.Statement()
		Expect(err).NotTo(HaveOccurred())
		Expect(statement.Kind).To(Equal(vault.KindAlert))
		Expect(statement.Body).To(MatchJSON(`{"grant":"grant-1","people":["alice"]}`))
		status = http.StatusBadGateway
		Expect(alert(ctx, grant)).To(HaveOccurred())
		status, who = http.StatusOK, nil
		Expect(alert(ctx, grant)).To(MatchError(ContainSubstring("nobody is there")), "an emergency that nobody hears of")
	})
})
