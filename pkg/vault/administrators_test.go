package vault_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// newcomer has a key of its own, and agreed to administer.
func (b *books) newcomer(id, person string) vault.Administrator {
	GinkgoHelper()
	organization, name, _ := strings.Cut(id, "/")
	a := vault.Administrator{Name: name, Person: person, Key: must(vault.Point(b.key(id).Public()))}
	Expect(a.Accept(ledger.Origin(ledger.Test, organization), b.signers[id].Key)).To(Succeed())
	return a
}

// change records other administrators than those of now.
func (b *books) change(organization string, edit func(*vault.Administrators), signers ...string) *vault.Signed {
	GinkgoHelper()
	next := b.state().Administration(organization)
	next.Revision++
	edit(&next)
	signed := b.say(organization, b.now, vault.KindAdministrators, next, signers...)
	b.record(organization, signed)
	return signed
}

func adding(those ...vault.Administrator) func(*vault.Administrators) {
	return func(next *vault.Administrators) { next.Admins = append(next.Admins, those...) }
}

// replacing puts somebody in the place of another.
func replacing(name string, by vault.Administrator) func(*vault.Administrators) {
	return func(next *vault.Administrators) {
		for i := range next.Admins {
			if next.Admins[i].Name == name {
				next.Admins[i] = by
			}
		}
	}
}

var _ = Describe("changing who administers an organization", func() {
	var b *books
	BeforeEach(func() { b = newBooks("acme", "partner") })

	suspend := func(member string, at time.Time, signer string) *vault.Signed {
		organization := vault.Signer{Name: signer}.Organization()
		return b.say(organization, at, vault.KindSuspend, vault.Suspend{Member: member, Reason: "lost"}, signer)
	}

	It("counts from its place in the ledger on, and leaves what was there before", func() {
		b.shared()
		old := suspend("acme/bob-iphone", b.now, "acme/admin-1")
		b.change("acme", replacing("admin-1", b.newcomer("acme/carla", "carla")), admins("acme")...)

		s := b.state()
		Expect(s.Ignored).To(BeEmpty(), "the policy, the envelope and the members that admin-1 signed still count")
		Expect(s.Envelopes).To(HaveKey(theSecret))
		names, need := s.Administrators("acme")
		Expect(names).To(ConsistOf("acme/carla", "acme/admin-2"))
		Expect(need).To(Equal(2))
		Expect([]bool{s.Admin("acme/admin-1"), s.Admin("acme/carla")}).To(Equal([]bool{false, true}))

		b.record("acme", old)
		Expect(b.state().Members["acme/bob-iphone"].Suspended).To(BeEmpty(), "admin-1 signed it before, and it came too late")
		Expect(b.state().Ignored).To(ConsistOf(ContainSubstring("nobody knows acme/admin-1")))

		b.record("acme", suspend("acme/bob-iphone", b.now, "acme/carla"))
		Expect(b.state().Members["acme/bob-iphone"].Suspended).To(ContainSubstring("lost"))
	})

	It("is known to a partner, whose ledger has what both signed", func() {
		p := b.shared()
		p.Spec.Revision++
		body, before := b.pinned(p), b.now
		b.change("partner", replacing("admin-2", b.newcomer("partner/pat", "pat")), admins("partner")...)

		stale := b.say("acme", before, vault.KindPolicy, body, admins("acme", "partner")...)
		b.record("acme", stale)
		Expect(b.state().Refused).NotTo(HaveKey(stale.ID()))
		Expect(b.state().Ignored).To(ConsistOf(ContainSubstring("nobody knows partner/admin-2")))
		Expect(b.state().InForce[theSecret].Body.Policy.Spec.Revision).To(Equal(p.Spec.Revision - 1))

		b.apply("acme", p, "acme/admin-1", "acme/admin-2", "partner/admin-1", "partner/pat")
		Expect(b.state().InForce[theSecret].Body.Policy.Spec.Revision).To(Equal(p.Spec.Revision))
	})

	DescribeTable("is refused", func(edit func(*vault.Administrators), signers []string, why string) {
		signed := b.change("acme", edit, signers...)
		b.refused(signed, why)
		names, _ := b.state().Administrators("acme")
		Expect(names).To(Equal(admins("acme")))
	},
		Entry("with too few signatures", func(n *vault.Administrators) { n.Need = 1 }, []string{"acme/admin-1"}, "1 of the 2 administrators"),
		Entry("for a list that is not the next one", func(n *vault.Administrators) { n.Revision++ }, admins("acme"), "is revision 2, and the next is 1"),
		Entry("with nobody left", func(n *vault.Administrators) { n.Admins, n.Need = nil, 0 }, admins("acme"), "needs 0 of its 0"),
		Entry("with too few people for how many have to sign", func(n *vault.Administrators) { n.Admins = n.Admins[:1] }, admins("acme"), "needs 2 of its 1"),
		Entry("with somebody twice", func(n *vault.Administrators) { n.Admins = append(n.Admins, n.Admins[0]) }, admins("acme"), "is there twice"),
		Entry("with another person for a key that is there", func(n *vault.Administrators) { n.Admins[0].Person = "mallory" }, admins("acme"), "did not agree"),
	)

	It("needs a new administrator to have agreed, with the key that counts, for this ledger", func() {
		agreed := b.newcomer("acme/carla", "carla")
		silent, swapped, elsewhere := agreed, agreed, b.newcomer("partner/carla", "carla")
		silent.Accepts = nil
		swapped.Key = must(vault.Point(b.key("acme/other").Public()))
		for _, a := range []vault.Administrator{silent, swapped, elsewhere} {
			b.refused(b.change("acme", adding(a), admins("acme")...), "carla did not agree")
		}
	})

	It("takes only the first of two changes that were made at once", func() {
		one, other := b.state().Administration("acme"), b.state().Administration("acme")
		one.Revision++
		other.Revision++
		adding(b.newcomer("acme/carla", "carla"))(&one)
		adding(b.newcomer("acme/dora", "dora"))(&other)
		first, second := b.say("acme", b.now, vault.KindAdministrators, one, admins("acme")...), b.say("acme", b.now, vault.KindAdministrators, other, admins("acme")...)
		b.record("acme", first)
		b.record("acme", second)
		b.refused(second, "is revision 1, and the next is 2")
		Expect(b.state().Admin("acme/carla")).To(BeTrue())
	})

	It("is the same to everybody, whatever the order of their network and whoever else signed", func() {
		next := b.state().Administration("acme")
		next.Revision++
		replacing("admin-1", b.newcomer("acme/carla", "carla"))(&next)
		signed := b.say("acme", b.now, vault.KindAdministrators, next, "acme/admin-1", "acme/admin-2", "partner/admin-1")
		b.record("acme", signed)
		for range 2 {
			b.refused(signed, "partner/admin-1 has nothing to say about who administers acme")
			slices.Reverse(b.network.Organizations)
		}
		alone := *signed
		alone.Signatures = signed.Signatures[:2]
		b.record("acme", &alone)
		Expect(b.state().Admin("acme/carla")).To(BeTrue(), "without that signature it counts")
	})

	It("leaves a member enrolled whose name an administrator got later", func() {
		b.enrol(b.member("acme/carla", "carla"))
		b.change("acme", adding(b.newcomer("acme/carla", "carla")), admins("acme")...)
		s := b.state()
		Expect(s.Ignored).To(BeEmpty())
		Expect(s.Members).To(HaveKey("acme/carla"))
		Expect(s.Admin("acme/carla")).To(BeTrue())
	})

	It("counts before what a partner's ledger has of the same second", func() {
		b.change("partner", replacing("admin-2", b.newcomer("partner/pat", "pat")), admins("partner")...)
		late := b.say("acme", b.now, vault.KindClear, vault.Clear{Trip: "t"}, "acme/admin-1", "partner/admin-2")
		b.recordFor("acme", late, b.network.Everybody()...)
		Expect(b.state().Ignored).To(ConsistOf(ContainSubstring("nobody knows partner/admin-2")))
	})

	It("counts the keys of one person once", func() {
		b.change("acme", adding(b.newcomer("acme/admin-1-mac", "admin-1")), admins("acme")...)
		m := b.member("acme/alice-iphone", "alice")
		alone := b.say("acme", b.now, vault.KindMember, m, "acme/admin-1", "acme/admin-1-mac")
		b.record("acme", alone)
		b.refused(alone, "1 of the 2 administrators")
		b.record("acme", b.say("acme", b.now, vault.KindMember, m, "acme/admin-1-mac", "acme/admin-2"))
		Expect(b.state().Members).To(HaveKey("acme/alice-iphone"))
	})

	It("never gives a member the name of an administrator, also of one who left", func() {
		b.change("acme", replacing("admin-1", b.newcomer("acme/carla", "carla")), admins("acme")...)
		b.signers["acme/spare"] = b.signers["acme/admin-2"]
		m := b.member("acme/admin-1", "alice")
		signed := b.say("acme", b.now, vault.KindMember, m, "acme/carla", "acme/admin-2")
		b.record("acme", signed)
		b.refused(signed, "acme/admin-1 is an administrator's name")
	})

	Describe("in what somebody has to know of an organization", func() {
		var carla vault.Administrator
		BeforeEach(func() {
			carla = b.newcomer("acme/carla", "carla")
			b.change("acme", replacing("admin-1", carla), admins("acme")...)
		})

		It("goes along, so that who has read no ledger yet knows them too", func() {
			known := b.state().Complete(b.network)
			Expect(b.network.Find("acme").Administrators).To(BeEmpty())
			Expect(known.Validate()).To(Succeed())
			var read vault.Network
			Expect(json.Unmarshal(must(json.Marshal(known)), &read)).To(Succeed())
			s := must(vault.NewState(&read, nil))
			Expect([]bool{s.Admin("acme/carla"), s.Admin("acme/admin-1")}).To(Equal([]bool{true, false}))
		})

		It("is found where a partner came too late to read it", func() {
			known := b.state().Complete(b.network)
			hidden := b.entries["acme"][1]
			b.entries["acme"][1] = ledger.Entry{Audience: hidden.Audience, Digest: hidden.Digest, At: hidden.At}
			Expect(b.state().Admin("acme/carla")).To(BeFalse())
			b.network = known
			Expect([]bool{b.state().Admin("acme/carla"), b.state().Admin("acme/admin-1")}).To(Equal([]bool{true, false}))
		})

		It("is not believed where the ledger has none of it", func() {
			known := b.state().Complete(b.network)
			b.entries["acme"], b.network = b.entries["acme"][:1], known
			Expect(b.state().Admin("acme/admin-1")).To(BeTrue())
		})

		It("comes from a partner's newer file, and never from one that says otherwise", func() {
			hidden := b.entries["acme"][1]
			known := b.state().Complete(b.network)
			b.entries["acme"][1] = ledger.Entry{Audience: hidden.Audience, Digest: hidden.Digest, At: hidden.At}
			b.network = must(b.network.Add(known))
			Expect(b.state().Admin("acme/carla")).To(BeTrue())

			other := *known
			other.Organizations = slices.Clone(known.Organizations)
			entry := hidden
			entry.Digest = strings.Repeat("0", 64)
			other.Find("acme").Administrators = []ledger.Entry{entry}
			Expect(b.network.Add(&other)).Error().To(MatchError(ContainSubstring("say otherwise who administers")))
		})

		It("is what the ledger says, where a network has a change that lost", func() {
			lost := b.state().Complete(b.network)
			next := vault.Administrators{Revision: 1, Need: 2, Admins: append(must(vault.NewState(b.network, nil)).Administration("acme").Admins, b.newcomer("acme/dora", "dora"))}
			lost.Find("acme").Administrators = []ledger.Entry{ledger.NewEntry(b.network.Everybody(), must(json.Marshal(b.say("acme", b.now, vault.KindAdministrators, next, admins("acme")...))))}
			Expect(lost.Validate()).To(Succeed())
			b.network = lost
			Expect(must(vault.NewState(b.state().Complete(lost), nil)).Admin("acme/dora")).To(BeFalse())
			Expect(b.state().Admin("acme/carla")).To(BeTrue())
		})

		It("is refused if it does not follow from the first entry", func() {
			known := b.state().Complete(b.network)
			first := &known.Find("acme").Administrators[0]
			forged := b.state().Administration("acme")
			*first = ledger.NewEntry(b.network.Everybody(), must(json.Marshal(b.say("acme", b.now, vault.KindAdministrators, forged, "acme/carla"))))
			Expect(known.Validate()).To(MatchError(ContainSubstring("the administrators of acme")))
		})

		It("still shows that a member was enrolled by those of its time", func() {
			enrolled := b.say("acme", b.now, vault.KindMember, b.member("acme/alice-iphone", "alice"), admins("acme")...)
			s := must(vault.NewState(b.state().Complete(b.network), nil))
			Expect(s.Vouched("acme", enrolled)).Error().NotTo(HaveOccurred())
			_, _, err := s.Authenticate("acme", enrolled)
			Expect(err).To(MatchError(ContainSubstring("nobody knows acme/admin-1")))
			few := b.say("acme", b.now, vault.KindMember, b.member("acme/bob-iphone", "bob"), "acme/admin-1")
			Expect(s.Vouched("acme", few)).Error().To(MatchError(ContainSubstring("1 of the 2 administrators")))
		})
	})
})

var _ = Describe("changing administrators at real ledgers", func() {
	ctx := context.Background()
	var s *served
	BeforeEach(func() { s = serve(ctx, "acme", "partner") })

	administer := func(change client.Administration, organization string) error {
		GinkgoHelper()
		admin := s.node(organization+"/admin-2", nil)
		d, err := client.Administer(ctx, admin, change)
		if err != nil {
			return err
		}
		Expect(d.Signed.Sign(s.signers[organization+"/admin-1"])).To(Succeed())
		return d.Record(ctx, admin)
	}
	reads := func(node *vault.Node, organization string) error {
		_, err := node.Reads(organization).Entries(ctx, 0)
		return err
	}

	It("lets the new one read and sign everywhere, and the one who left nowhere", func() {
		left, carla := s.node("acme/admin-1", nil), s.newcomer("acme/carla", "carla")
		Expect(reads(left, "partner")).To(Succeed())
		Expect(administer(client.Administration{Add: &carla, Remove: "admin-1", Reason: "left"}, "acme")).To(Succeed())
		s.ahead += 10 * time.Second

		node := s.node("acme/carla", nil)
		for _, organization := range []string{"acme", "partner"} {
			Expect(reads(node, organization)).To(Succeed(), organization)
			Expect(reads(left, organization)).To(MatchError(ContainSubstring("nobody knows acme/admin-1")), organization)
		}
		s.now = s.clock()
		d := must(client.Enrol(node, s.member("acme/alice-iphone", "alice")))
		Expect(d.Signed.Sign(s.signers["acme/admin-2"])).To(Succeed())
		Expect(d.Record(ctx, node)).To(Succeed())
		late := must(client.Enrol(left, s.member("acme/bob-iphone", "bob")))
		Expect(late.Signed.Sign(s.signers["acme/admin-2"])).To(Succeed())
		Expect(node.Record(ctx, &late.Signed)).To(MatchError(ContainSubstring("nobody knows acme/admin-1")))
	})

	It("lets a ledger take what a partner's new administrator signed", func() {
		pat := s.newcomer("partner/pat", "pat")
		Expect(administer(client.Administration{Add: &pat}, "partner")).To(Succeed())
		s.ahead += 10 * time.Second
		signed := must(vault.NewSigned(vault.KindClear, ledger.Origin(ledger.Test, "acme"), s.clock(), nil, vault.Clear{Trip: "t"}))
		Expect(signed.Sign(s.signers["acme/admin-1"])).To(Succeed())
		Expect(signed.Sign(s.signers["partner/pat"])).To(Succeed())
		Expect(s.node("acme/admin-1", nil).Record(ctx, signed)).To(Succeed())
	})

	It("says before anybody signs what no ledger would take", func() {
		s.join(ctx, s.member("acme/alice-iphone", "alice"))
		clash := s.newcomer("acme/alice-iphone", "alice")
		Expect(administer(client.Administration{Add: &clash}, "acme")).To(MatchError(ContainSubstring("acme/alice-iphone is a member's name")))
		Expect(administer(client.Administration{Remove: "admin-2", Need: 1}, "acme")).To(MatchError(ContainSubstring("another administrator has to remove you")))
		Expect(administer(client.Administration{Remove: "nobody"}, "acme")).To(MatchError(ContainSubstring("nobody is not an administrator")))
		Expect(administer(client.Administration{Remove: "admin-1"}, "acme")).To(MatchError(ContainSubstring("needs 2 of its 1")))
		before := s.signers["acme/admin-2"]
		own := s.newcomer("acme/admin-2", "admin-2")
		s.signers["acme/admin-2"] = before
		Expect(administer(client.Administration{Add: &own}, "acme")).To(MatchError(ContainSubstring("needs another name")))
		Expect(administer(client.Administration{Remove: "admin-1", Need: 1}, "acme")).To(Succeed())
	})
})
