package vault_test

import (
	"context"
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
)

var _ = Describe("a hub", func() {
	ctx := context.Background()
	var s *served
	var hub *vault.Node
	BeforeEach(func() {
		s = serve(ctx, "acme", "partner")
		member := vault.Member{Organization: "acme", Name: "hub", Role: vault.RoleHub, SignKey: must(vault.Point(s.key("acme/hub").Public()))}
		hub = s.node("acme/hub", s.join(ctx, member))
	})

	It("reads every ledger as its organization, until it is suspended", func() {
		state := must(hub.Sync(ctx))
		Expect(state.Members).To(HaveKey("acme/hub"))
		Expect(client.Suspend(ctx, s.node("acme/admin-1", nil), "acme/hub", "we leave")).To(Succeed())
		_, err := hub.Sync(ctx)
		Expect(err).To(MatchError(ContainSubstring("acme/hub is suspended: we leave")))
	})

	It("states nothing in a ledger, whatever it is", func() {
		for kind, body := range map[vault.Kind]any{
			vault.KindRequest: vault.Request{Secret: "s"}, vault.KindRefusal: vault.Refusal{Request: "r"}, vault.KindTrip: vault.Trip{Vault: "acme/a"}, vault.KindObservation: vault.Observation{Vault: "acme/a"},
		} {
			_, err := hub.State(ctx, kind, nil, body)
			Expect(err).To(MatchError(ContainSubstring("acme/hub is a hub, which only reads")), string(kind))
		}
	})

	It("counts for nothing where a ledger took its statement all the same", func() {
		b := newBooks("acme")
		b.enrol(vault.Member{Organization: "acme", Name: "hub", Role: vault.RoleHub, SignKey: must(vault.Point(b.key("acme/hub").Public()))})
		signed := b.say("acme", b.now, vault.KindRefusal, vault.Refusal{Request: "r"}, "acme/hub")
		b.record("acme", signed)
		state := b.state()
		Expect(state.Refusals).To(BeEmpty())
		Expect(state.Refused[signed.ID()]).To(ContainSubstring("only reads"))
	})

	It("is told things that no ledger takes", func() {
		admin := s.node("acme/admin-1", nil)
		for _, kind := range []vault.Kind{vault.KindConnect, vault.KindInvite, vault.KindAddress, vault.KindWebhook, vault.KindWatch, vault.KindAlert, vault.KindNetwork} {
			signed := must(vault.NewSigned(kind, admin.Origin(), admin.Now(), nil, json.RawMessage(`{}`)))
			Expect(signed.Sign(admin.Signer)).To(Succeed())
			Expect(admin.Record(ctx, signed)).To(MatchError(ContainSubstring("is not for a ledger")), string(kind))
		}
	})
})
