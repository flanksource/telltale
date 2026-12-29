package vault_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

var witnesses = &policy.Witnesses{Need: 1, Members: []string{"acme-aws-1", "partner-aws"}}

var _ = Describe("the witnesses of a policy", func() {
	Describe("by what the ledgers say", func() {
		var b *books
		var p policy.VaultPolicy
		unseen := errors.New("nobody saw it")
		BeforeEach(func() {
			b = newBooks("acme", "partner")
			p = b.shared()
			p.Spec.Revision, p.Spec.Witnesses = 2, witnesses
		})

		It("have to see a revision before it is in force, and nothing goes on without it", func() {
			b.witnessed = func(vault.Where, ledger.Quorum) (time.Time, error) { return time.Time{}, unseen }
			signed := b.apply("acme", p, admins("acme", "partner")...)
			b.refused(signed, "nobody saw it")
			s := b.state()
			Expect(s.InForce[theSecret].Body.Policy.Spec.Revision).To(Equal(1))
			Expect(s.Waiting[theSecret]).To(HaveField("Revision", 2))

			var asked ledger.Quorum
			b.witnessed = func(_ vault.Where, quorum ledger.Quorum) (time.Time, error) { asked = quorum; return b.now, nil }
			s = b.state()
			Expect(s.InForce[theSecret].Body.Policy.Spec.Revision).To(Equal(2))
			Expect(s.Waiting).To(BeEmpty())
			Expect(asked).To(And(HaveField("Need", 1), HaveField("Keys", ConsistOf(HaveField("Name", "partner/partner-aws")))), "Acme's own vault does not count for Acme's ledger")
		})

		It("do not hold up a secret for a revision that not everybody signed", func() {
			b.witnessed = func(vault.Where, ledger.Quorum) (time.Time, error) { return time.Time{}, unseen }
			b.apply("acme", p, admins("acme")...)
			Expect(b.state().Waiting).To(BeEmpty())
		})

		It("can be replaced when they are gone, by who shares the secret", func() {
			b.witnessed = func(vault.Where, ledger.Quorum) (time.Time, error) { return time.Time{}, unseen }
			b.apply("acme", p, admins("acme", "partner")...)
			p.Spec.Revision, p.Spec.Witnesses = 3, nil
			b.apply("acme", p, admins("acme", "partner")...)
			s := b.state()
			Expect(s.InForce[theSecret].Body.Policy.Spec.Revision).To(Equal(3))
			Expect(s.Waiting).To(BeEmpty())
		})

		It("do not hold up a secret whose organizations signed another policy with that revision", func() {
			b.witnessed = func(vault.Where, ledger.Quorum) (time.Time, error) { return time.Time{}, unseen }
			b.apply("acme", p, admins("acme", "partner")...)
			p.Spec.Witnesses = nil
			b.apply("acme", p, admins("acme", "partner")...)
			s := b.state()
			Expect(s.InForce[theSecret].Body.Policy.Spec.Revision).To(Equal(2))
			Expect(s.Waiting).To(BeEmpty())
		})

		It("order nothing themselves, since a ledger chooses which of their signatures somebody gets", func() {
			var late time.Duration
			b.witnessed = func(where vault.Where, _ ledger.Quorum) (time.Time, error) {
				return b.entries[where.Organization][where.Index].Time().Add(late), nil
			}
			b.apply("acme", p, admins("acme", "partner")...)
			second := b.put(2, admins("acme")...)
			b.pass(time.Minute)
			p.Spec.Revision = 3
			b.apply("partner", p, admins("partner", "acme")...)
			for _, late = range []time.Duration{0, 4 * time.Minute} {
				s := b.state()
				Expect(s.InForce[theSecret].Body.Policy.Spec.Revision).To(Equal(3))
				Expect(s.Envelopes[theSecret].ID).To(Equal(second.ID()), "witnesses %s late", late)
			}
		})

		It("stop everybody who is not shown them in time, rather than have them go on with an older secret", func() {
			b.witnessed = func(vault.Where, ledger.Quorum) (time.Time, error) { return b.now, nil }
			b.apply("acme", p, admins("acme", "partner")...)
			second := b.put(2, admins("acme")...)
			b.witnessed = func(where vault.Where, _ ledger.Quorum) (time.Time, error) {
				at := b.entries[where.Organization][where.Index].Time()
				if where.Index == int64(len(b.entries["acme"])-1) {
					at = at.Add(time.Hour)
				}
				return at, nil
			}
			b.refused(second, "record it again")
			s := b.state()
			Expect(s.Unseen[second.ID()]).To(BeFalse(), "waiting does not help")
			Expect(s.Envelopes[theSecret].Body.Version).To(Equal(1))
			Expect(s.Waiting[theSecret]).To(HaveField("Version", 2))

			b.record("acme", second)
			b.witnessed = func(where vault.Where, _ ledger.Quorum) (time.Time, error) {
				return b.entries[where.Organization][where.Index].Time(), nil
			}
			s = b.state()
			Expect(s.Envelopes[theSecret].Body.Version).To(Equal(2))
			Expect(s.Waiting).To(BeEmpty())
		})

		It("keep a ledger from dating an entry back", func() {
			seen := map[vault.Where]time.Time{}
			b.witnessed = func(where vault.Where, _ ledger.Quorum) (time.Time, error) {
				if at, there := seen[where]; there {
					return at, nil
				}
				return b.entries[where.Organization][where.Index].Time(), nil
			}
			b.apply("acme", p, admins("acme", "partner")...)
			late := b.say("acme", b.now, vault.KindEnvelope, b.seal(2), admins("acme")...)
			between := b.now
			b.pass(vault.Clocks)
			p.Spec.Revision = 3
			b.apply("partner", p, admins("partner", "acme")...)
			b.pass(time.Minute)
			b.record("acme", late)
			// The ledger says that it was there before revision 3, and the witnesses know better.
			last := len(b.entries["acme"]) - 1
			b.entries["acme"][last].At = between.Unix()
			seen[vault.Where{Organization: "acme", Index: int64(last)}] = b.now
			b.refused(late, "and its witnesses saw it at")
		})

		It("no longer count for now once they are suspended or have another key", func() {
			b.witnessed = func(vault.Where, ledger.Quorum) (time.Time, error) { return b.now, nil }
			b.apply("acme", p, admins("acme", "partner")...)
			names := func(now bool) (names []string) {
				s := b.state()
				for _, organization := range []string{"partner", "acme"} {
					quorum, needed := s.Quorum(&s.InForce[theSecret].Body, organization, now)
					Expect(needed).To(BeTrue())
					for _, key := range quorum.Keys {
						names = append(names, key.Name)
					}
				}
				return names
			}
			Expect(names(true)).To(Equal([]string{"acme/acme-aws-1", "partner/partner-aws"}))
			b.pass(time.Second)
			b.record("acme", b.say("acme", b.now, vault.KindSuspend, vault.Suspend{Member: "acme/acme-aws-1", Reason: "broken into"}, "acme/admin-1"))
			b.pass(time.Second)
			b.enrol(b.member("partner/partner-aws", ""))
			Expect(names(true)).To(BeEmpty())
			Expect(names(false)).To(HaveLen(2), "what they saw before stays")
		})
	})

	It("are vaults that the ledgers ask on their own", func() {
		ctx := context.Background()
		s := serve(ctx, "acme", "partner")
		clouds := map[string]*httptest.Server{}
		for id, person := range map[string]string{"acme/alice-iphone": "alice", "acme/alice-mac": "alice", "acme/bob-iphone": "bob", "partner/carol-iphone": "carol", "partner/dan-mac": "dan", "acme/acme-aws-1": "", "acme/acme-aws-2": "", "partner/partner-aws": ""} {
			m := s.member(id, person)
			if person == "" {
				clouds[id] = httptest.NewServer(must(s.node(id, nil).Witness(GinkgoT().TempDir())))
				DeferCleanup(clouds[id].Close)
				m.URL = clouds[id].URL
			}
			s.join(ctx, m)
		}
		admin := s.node("acme/admin-1", nil)
		p := example()
		p.Spec.Witnesses = witnesses
		s.ahead += 10 * time.Second
		draft := must(client.Apply(ctx, admin, &p))
		for _, name := range []string{"acme/admin-2", "partner/admin-1", "partner/admin-2"} {
			Expect(draft.Signed.Sign(s.signers[name])).To(Succeed())
		}
		// Nobody has told Acme's ledger yet that the partner has a vault.
		go func() {
			defer GinkgoRecover()
			time.Sleep(1500 * time.Millisecond)
			Expect(s.keepers["acme"].Follow(ctx)).To(Succeed())
		}()
		Expect(draft.Record(ctx, admin)).To(Succeed())

		// The partner's ledger learns of the policy from Acme's.
		now := func() error {
			state := must(admin.Sync(ctx))
			return state.Witnessed(&state.InForce[theSecret].Body, s.clock())
		}
		Expect(now()).To(MatchError(ContainSubstring("telltale-vault/test/partner has 0 of 1")))
		s.ahead += 10 * time.Second
		Expect(s.keepers["partner"].Follow(ctx)).To(Succeed())
		Expect(now()).To(Succeed())

		clouds["partner/partner-aws"].Close()
		s.ahead += time.Minute
		Expect(client.Suspend(ctx, admin, "acme/bob-iphone", "lost")).To(MatchError(And(ContainSubstring("acme/bob-iphone is suspended, but the witnesses of policy partner-deploy have not seen that yet"), ContainSubstring("telltale-vault/test/acme has 0 of 1"))))
		Expect(must(admin.Sync(ctx)).Members["acme/bob-iphone"].Suspended).To(ContainSubstring("lost"))
		Expect(slices.Sorted(func(yield func(string) bool) {
			for name := range s.keepers["acme"].Witnesses(must(s.logs["acme"].All("acme"))) {
				if !yield(name) {
					return
				}
			}
		})).To(Equal([]string{"acme/acme-aws-1", "partner/partner-aws"}))
	})
})
