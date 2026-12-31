package vault_test

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/executor"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/network"
)

const theSecret = "github-app-key"

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

// books are ledgers without their servers: whoever writes them can lie, and the
// state has to follow from them all the same.
type books struct {
	network *vault.Network
	apple   *authority.Authority
	signers map[string]vault.Signer
	entries map[string][]ledger.Entry
	// witnessed is by when witnesses had seen an entry, if they did.
	witnessed func(where vault.Where, quorum ledger.Quorum) (time.Time, error)
	now       time.Time
}

func newBooks(organizations ...string) *books {
	GinkgoHelper()
	b := &books{apple: must(authority.New("apple")), signers: map[string]vault.Signer{}, entries: map[string][]ledger.Entry{}, now: time.Now().UTC().Truncate(time.Second)}
	pem := string(b.apple.PEM())
	b.network = &vault.Network{Apps: []string{network.AppID}, Emulated: &vault.Emulated{Nitro: pem, Apple: pem, Web: pem}}
	for _, name := range organizations {
		genesis := vault.Genesis{Organization: name, Need: 2}
		for _, admin := range []string{"admin-1", "admin-2"} {
			genesis.Admins = append(genesis.Admins, vault.Admin{Name: admin, Key: must(vault.Point(b.key(name + "/" + admin).Public()))})
		}
		o := must(client.Begin{Environment: ledger.Test, Genesis: genesis, Seed: ledger.NewSeed(), Now: b.now}.Make())
		b.network.Organizations = append(b.network.Organizations, *o)
		b.entries[name] = []ledger.Entry{o.First}
	}
	return b
}

func (b *books) key(name string) *ecdsa.PrivateKey {
	GinkgoHelper()
	key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	b.signers[name] = vault.Signer{Name: name, Key: key}
	return key
}

func (b *books) pass(d time.Duration) { b.now = b.now.Add(d) }

func (b *books) say(organization string, at time.Time, kind vault.Kind, body any, signers ...string) *vault.Signed {
	GinkgoHelper()
	signed := must(vault.NewSigned(kind, ledger.Origin(ledger.Test, organization), at, b.network.Everybody(), body))
	for _, name := range signers {
		Expect(signed.Sign(b.signers[name])).To(Succeed())
	}
	return signed
}

// record adds a statement a second later, for everybody to read.
func (b *books) record(organization string, signed *vault.Signed) {
	GinkgoHelper()
	b.pass(time.Second)
	b.recordFor(organization, signed, b.network.Everybody()...)
}

func (b *books) recordFor(organization string, signed *vault.Signed, readers ...string) {
	GinkgoHelper()
	entry := ledger.NewEntry(readers, must(json.Marshal(signed)))
	entry.At = b.now.Unix()
	b.entries[organization] = append(b.entries[organization], entry)
}

func admins(organizations ...string) (names []string) {
	for _, name := range organizations {
		names = append(names, name+"/admin-1", name+"/admin-2")
	}
	return names
}

func (b *books) state() *vault.State {
	GinkgoHelper()
	copies := map[string]vault.Books{}
	for name, entries := range b.entries {
		copies[name] = vault.Books{Entries: entries, Fresh: b.now, Witnessed: func(index int64, quorum ledger.Quorum) (time.Time, error) {
			return b.witnessed(vault.Where{Organization: name, Index: index}, quorum)
		}}
	}
	return must(vault.NewState(b.network, copies))
}

// member makes one with new keys.
func (b *books) member(id, person string) vault.Member {
	GinkgoHelper()
	organization, name, _ := strings.Cut(id, "/")
	share := must(ecdh.P256().GenerateKey(rand.Reader))
	m := vault.Member{Organization: organization, Name: name, Role: vault.RoleDevice, Person: person, SignKey: must(vault.Point(b.key(id).Public())), ShareKey: share.PublicKey().Bytes()}
	if person == "" {
		arn := func(service, rest string) string { return "arn:aws:" + service + ":us-east-1:111111111111:" + rest }
		m.Role, m.URL = vault.RoleVault, "http://"+name
		m.AWS = &vault.AWS{Account: "111111111111", Region: "us-east-1", Issuer: "https://issuer.example", Role: arn("iam", "role/vault"), ObserverRole: arn("iam", "role/observer"), Key: arn("kms", "key/"+name),
			Trail: arn("cloudtrail", "trail/vault"), Bucket: "logs", Canaries: []string{arn("secretsmanager", "secret:a")}, Probe: arn("secretsmanager", "secret:b")}
		return m
	}
	object := must(b.apple.Apple(authority.App{ID: network.AppID, ClientDataHash: must(m.ClientDataHash()), Category: 4, At: b.now}))
	m.Device = &vault.Device{Platform: vault.Simulated, AppID: network.AppID, Attestation: object}
	return m
}

func (b *books) enrol(m vault.Member) *vault.Signed {
	GinkgoHelper()
	signed := b.say(m.Organization, b.now, vault.KindMember, m, admins(m.Organization)...)
	b.record(m.Organization, signed)
	return signed
}

func (b *books) observer(id string) *vault.Signed {
	GinkgoHelper()
	organization, name, _ := strings.Cut(id, "/")
	return b.enrol(vault.Member{Organization: organization, Name: name, Role: vault.RoleObserver, SignKey: must(vault.Point(b.key(id).Public()))})
}

// everybody enrols who the example policy is for.
func (b *books) everybody() {
	GinkgoHelper()
	for id, person := range map[string]string{"acme/alice-iphone": "alice", "acme/alice-mac": "alice", "acme/bob-iphone": "bob", "partner/carol-iphone": "carol", "partner/dan-mac": "dan", "acme/acme-aws-1": "", "acme/acme-aws-2": "", "partner/partner-aws": ""} {
		b.enrol(b.member(id, person))
	}
	b.observer("acme/watcher")
	b.observer("partner/watcher")
}

func example() policy.VaultPolicy {
	GinkgoHelper()
	p := must(policy.Decode(must(os.ReadFile("../../examples/vault/partner-deploy.yaml"))))
	p.Spec.Witnesses = nil
	return *p
}

func (b *books) pinned(p policy.VaultPolicy) vault.Policy {
	GinkgoHelper()
	return vault.Policy{Policy: p, Members: must(b.state().Pins(&p))}
}

func (b *books) apply(ledgerOf string, p policy.VaultPolicy, signers ...string) *vault.Signed {
	GinkgoHelper()
	signed := b.say(ledgerOf, b.now, vault.KindPolicy, b.pinned(p), signers...)
	b.record(ledgerOf, signed)
	return signed
}

func (b *books) seal(version int) *envelope.Envelope {
	GinkgoHelper()
	return must(executor.Seal(b.state(), theSecret, version, []byte("the key")))
}

func (b *books) put(version int, signers ...string) *vault.Signed {
	GinkgoHelper()
	organization := vault.Signer{Name: signers[0]}.Organization()
	signed := b.say(organization, b.now, vault.KindEnvelope, b.seal(version), signers...)
	b.record(organization, signed)
	return signed
}

func (b *books) refused(signed *vault.Signed, reason string) {
	GinkgoHelper()
	Expect(b.state().Refused).To(HaveKeyWithValue(signed.ID(), ContainSubstring(reason)))
}

func (b *books) shared() policy.VaultPolicy {
	GinkgoHelper()
	b.everybody()
	p := example()
	b.apply("acme", p, admins("acme", "partner")...)
	b.put(1, admins("acme")...)
	s := b.state()
	Expect(s.Ignored).To(BeEmpty())
	Expect(s.Envelopes[theSecret].Body.Version).To(Equal(1))
	return p
}

var _ = Describe("the state that follows from the ledgers", func() {
	var b *books
	BeforeEach(func() { b = newBooks("acme", "partner") })

	It("does not count a statement that some of its readers were kept from", func() {
		b.shared()
		suspension := b.say("acme", b.now, vault.KindSuspend, vault.Suspend{Member: "acme/bob-iphone", Reason: "lost"}, "acme/admin-1")
		b.recordFor("acme", suspension, "acme")
		b.refused(suspension, "the suspend is recorded for acme to read, and was signed for acme, partner")

		b.record("acme", suspension)
		s := b.state()
		Expect(s.Members["acme/bob-iphone"].Suspended).To(ContainSubstring("lost"))
		Expect(s.Refused).NotTo(HaveKey(suspension.ID()), "it counts once it is there as it was signed")
	})

	// alone is a policy that Acme could satisfy without the partner.
	alone := func(p policy.VaultPolicy) policy.VaultPolicy {
		p.Spec.Revision++
		p.Spec.Organizations = []string{"acme"}
		p.Spec.Groups = []policy.Group{{Name: "people", Need: 1, Members: []string{"alice-iphone", "bob-iphone"}}, {Name: "clouds", Need: 1, Members: []string{"acme-aws-1", "acme-aws-2"}}}
		p.Spec.Executors.Members = []string{"acme-aws-1"}
		p.Spec.Trust = slices.Clone(p.Spec.Trust)
		p.Spec.Trust[0].Observers = policy.Observers{Need: 1}
		return p
	}

	Describe("a policy", func() {
		It("cannot leave out who shares the secret now, unless they sign it", func() {
			p := b.shared()
			taken := b.apply("acme", alone(p), admins("acme")...)
			b.refused(taken, "0 of the 2 administrators that partner needs signed it")
			Expect(b.state().InForce[theSecret].Body.Policy.Spec.Organizations).To(Equal([]string{"acme", "partner"}))

			agreed := b.apply("acme", alone(p), admins("acme", "partner")...)
			s := b.state()
			Expect(s.Refused).NotTo(HaveKey(agreed.ID()))
			Expect(s.InForce[theSecret].ID).To(Equal(agreed.ID()))
		})

		It("counts once every signature is there, also when it was recorded too early", func() {
			b.everybody()
			signed := b.say("acme", b.now, vault.KindPolicy, b.pinned(example()), admins("acme")...)
			b.record("acme", signed)
			b.refused(signed, "partner needs")
			for _, name := range admins("partner") {
				Expect(signed.Sign(b.signers[name])).To(Succeed())
			}
			b.record("acme", signed)
			s := b.state()
			Expect(s.InForce).To(HaveKey(theSecret))
			Expect(s.Refused).To(BeEmpty())
		})

		It("is in force for all of its secrets or for none", func() {
			p := b.shared()
			other := example()
			other.Name, other.Spec.Secrets = "another", []string{"release-key"}
			b.apply("acme", other, admins("acme", "partner")...)
			before := b.state().InForce[theSecret].ID
			p.Spec.Revision, p.Spec.Secrets = 2, []string{theSecret, "release-key"}
			b.refused(b.apply("acme", p, admins("acme", "partner")...), "secret release-key is of policy another already")
			s := b.state()
			Expect(s.InForce[theSecret].ID).To(Equal(before))
			Expect(s.Policies).To(HaveLen(2))
		})

		It("keeps its secret when an organization that comes first by name claims it later", func() {
			b = newBooks("aaa", "acme", "partner")
			p := b.shared()
			b.enrol(b.member("aaa/zoe-iphone", "zoe"))
			b.enrol(b.member("aaa/aaa-aws", ""))
			claim := alone(p)
			claim.Name, claim.Spec.Revision, claim.Spec.Organizations = "claim", 9, []string{"aaa"}
			claim.Spec.Groups = []policy.Group{{Name: "people", Need: 1, Members: []string{"zoe-iphone"}}, {Name: "clouds", Need: 1, Members: []string{"aaa-aws"}}}
			claim.Spec.Executors.Members = []string{"aaa-aws"}
			signed := b.apply("aaa", claim, admins("aaa", "acme", "partner")...)
			b.refused(signed, "secret github-app-key is of policy partner-deploy already")
			Expect(b.state().InForce[theSecret].Body.Policy.Name).To(Equal("partner-deploy"))
		})

		It("outlives a member that is enrolled again with something else", func() {
			b.shared()
			changed := b.member("acme/acme-aws-1", "")
			changed.URL = "http://moved"
			b.enrol(changed)
			s := b.state()
			Expect(s.Ignored).To(BeEmpty())
			inForce := &s.InForce[theSecret].Body
			Expect(s.Holder(inForce, "acme-aws-1")).To(BeNil(), "it needs a new policy itself")
			Expect(s.Holder(inForce, "acme-aws-2")).NotTo(BeNil())
			Expect(s.Envelopes[theSecret].Body.Version).To(Equal(1))
		})
	})

	It("has a policy fail that needs Apple's evidence of a Mac without it", func() {
		b.everybody()
		mac := b.member("acme/alice-mac", "alice")
		mac.Device = &vault.Device{Platform: vault.MacOS}
		b.enrol(mac)
		p := example()
		p.Spec.RequireAttestedDevices = true
		pinned := b.pinned(p)
		Expect(b.state().CheckPolicy(&pinned)).To(MatchError(ContainSubstring("alice-mac has no proof from Apple")))
		p.Spec.RequireAttestedDevices = false
		pinned = b.pinned(p)
		Expect(b.state().CheckPolicy(&pinned)).To(Succeed())
	})

	Describe("an envelope", func() {
		It("needs as many administrators as its organization does", func() {
			b.shared()
			b.refused(b.put(2, "acme/admin-1"), "1 of the 2 administrators that acme needs signed it")
			Expect(b.state().Envelopes[theSecret].Body.Version).To(Equal(1))
			b.put(2, admins("partner")...)
			Expect(b.state().Envelopes[theSecret].Body.Version).To(Equal(2))
		})

		It("is of the policy that was in force when it was recorded", func() {
			p := b.shared()
			old := b.say("acme", b.now, vault.KindEnvelope, b.seal(2), admins("acme")...)
			p.Spec.Revision++
			b.apply("acme", p, admins("acme", "partner")...)
			Expect(b.state().Envelopes[theSecret].Body.Version).To(Equal(1), "the first stays until it is split again")
			b.record("acme", old)
			b.refused(old, "not in force any more")
		})

		It("cannot give two holders the same share", func() {
			b.shared()
			sealed := b.seal(2)
			sealed.Groups[0].Shares[1].Index = 1
			signed := b.say("acme", b.now, vault.KindEnvelope, sealed, admins("acme")...)
			b.record("acme", signed)
			b.refused(signed, "has index 1, not 2")
		})
	})

	Describe("a statement that is recorded again", func() {
		It("does not bring back a key that was replaced", func() {
			b.everybody()
			stolen := b.signers["acme/bob-iphone"]
			first := b.enrol(b.member("acme/carl-iphone", "carl"))
			old := b.signers["acme/carl-iphone"]
			b.enrol(b.member("acme/carl-iphone", "carl"))
			current := b.state().Members["acme/carl-iphone"].Digest
			b.record("acme", first)
			Expect(b.state().Members["acme/carl-iphone"].Digest).To(Equal(current))
			Expect(old.Key).NotTo(Equal(stolen.Key))

			never := b.say("acme", b.now, vault.KindMember, b.member("acme/bob-iphone", "bob"), admins("acme")...)
			b.pass(time.Second)
			b.enrol(b.member("acme/bob-iphone", "bob"))
			b.record("acme", never)
			b.refused(never, "was enrolled or suspended after this was signed")
		})

		It("counts where it was first", func() {
			b.shared()
			request := b.say("acme", b.now, vault.KindRequest, vault.Request{Secret: theSecret, Policy: b.state().Envelopes[theSecret].Body.Policy}, "acme/alice-iphone")
			b.record("acme", request)
			where := b.state().Requests[request.ID()].Where
			b.pass(time.Hour)
			b.record("acme", request)
			Expect(b.state().Requests[request.ID()].Where).To(Equal(where))
		})
	})

	Describe("a member", func() {
		suspend := func(by, member string) *vault.Signed {
			GinkgoHelper()
			organization := vault.Signer{Name: by}.Organization()
			signed := b.say(organization, b.now, vault.KindSuspend, vault.Suspend{Member: member, Reason: "lost"}, by)
			b.record(organization, signed)
			return signed
		}

		It("is suspended only by its own organization, and by its right name", func() {
			b.everybody()
			b.refused(suspend("acme/admin-1", "partner/carol-iphone"), "acme cannot suspend partner/carol-iphone")
			b.refused(suspend("acme/admin-1", "acme/alice-iphnoe"), "acme/alice-iphnoe is not enrolled")
			b.refused(suspend("acme/admin-1", "acme/admin-2"), "acme/admin-2 is not enrolled")
			Expect(b.state().Members["partner/carol-iphone"].Suspended).To(BeEmpty())
		})

		It("says nothing that counts once it is suspended, and comes back when it is enrolled again", func() {
			b.shared()
			before := b.state().Members["acme/alice-iphone"].Member
			suspend("acme/admin-1", "acme/alice-iphone")
			request := vault.Request{Secret: theSecret, Policy: b.state().Envelopes[theSecret].Body.Policy}
			late := b.say("acme", b.now, vault.KindRequest, request, "acme/alice-iphone")
			b.record("acme", late)
			b.refused(late, "acme/alice-iphone is suspended: lost (acme/admin-1)")
			b.pass(time.Second)
			b.enrol(before)
			Expect(b.state().Members["acme/alice-iphone"].Suspended).To(BeEmpty())
		})

		It("is not enrolled as of a time that is still to come", func() {
			b.everybody()
			m := b.state().Members["acme/acme-aws-1"].Member
			signed := b.say("acme", b.now.AddDate(70, 0, 0), vault.KindMember, m, admins("acme")...)
			b.record("acme", signed)
			b.refused(signed, "which is still to come")
			Expect(b.state().Members["acme/acme-aws-1"].Since).To(BeTemporally("<=", b.now))
		})

		It("keeps the time at which it first was", func() {
			b.everybody()
			first := b.state().Members["acme/acme-aws-1"]
			b.pass(time.Hour)
			b.enrol(first.Member)
			again := b.state().Members["acme/acme-aws-1"]
			Expect(again.First).To(BeTemporally("==", first.Since))
			Expect(again.Since).To(BeTemporally(">", first.Since))
		})

		It("has its keys in an app that the network accepts", func() {
			b.network.Apps = []string{"TEAM.com.example.other"}
			signed := b.enrol(b.member("acme/alice-iphone", "alice"))
			b.refused(signed, "the network accepts only")
		})
	})

	Describe("a tripped canary", func() {
		trip := func(by string) *vault.Signed {
			GinkgoHelper()
			organization := vault.Signer{Name: by}.Organization()
			signed := b.say(organization, b.now, vault.KindTrip, vault.Trip{Vault: "acme/acme-aws-1", Canary: "a", Event: fmt.Sprint(b.now.UnixNano())}, by)
			b.record(organization, signed)
			return signed
		}
		clear := func(id string, signers ...string) *vault.Signed {
			GinkgoHelper()
			signed := b.say("acme", b.now, vault.KindClear, vault.Clear{Trip: id, Reason: "a drill"}, signers...)
			b.record("acme", signed)
			return signed
		}

		It("stays when its observer is suspended and its vault enrolled again", func() {
			b.shared()
			id := trip("acme/watcher").ID()
			b.record("acme", b.say("acme", b.now, vault.KindSuspend, vault.Suspend{Member: "acme/watcher", Reason: "noise"}, "acme/admin-1"))
			changed := b.member("acme/acme-aws-1", "")
			b.enrol(changed)
			Expect(b.state().Trips).To(HaveKey(id))
			b.refused(clear(id, admins("acme")...), "partner needs")
			clear(id, admins("acme", "partner")...)
			Expect(b.state().Trips).To(BeEmpty())
		})

		It("is not of an observer whose organization has nothing to do with the vault", func() {
			b = newBooks("acme", "partner", "stranger")
			b.shared()
			b.observer("stranger/watcher")
			b.refused(trip("stranger/watcher"), "stranger/watcher does not observe acme/acme-aws-1")
		})

		It("stays cleared when another organization joins", func() {
			b = newBooks("acme", "newcomer", "partner")
			p := b.shared()
			id := trip("partner/watcher").ID()
			clear(id, admins("acme", "partner")...)
			b.pass(time.Minute)
			b.enrol(b.member("newcomer/nina-iphone", "nina"))
			p.Spec.Revision++
			p.Spec.Organizations = []string{"acme", "newcomer", "partner"}
			p.Spec.Groups = append(slices.Clone(p.Spec.Groups), policy.Group{Name: "newcomer-people", Need: 1, Members: []string{"nina-iphone"}})
			b.apply("acme", p, admins("acme", "newcomer", "partner")...)
			s := b.state()
			Expect(s.Affected("acme/acme-aws-1")).To(ContainElement("newcomer"))
			Expect(s.Trips).To(BeEmpty())
		})
	})
})
