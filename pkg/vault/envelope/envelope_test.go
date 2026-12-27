package envelope_test

import (
	"crypto/ecdh"
	"crypto/rand"
	"fmt"
	mathrand "math/rand/v2"
	"slices"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/envelope"
)

func TestEnvelope(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault envelope")
}

// party is a holder with a software key.
type party struct {
	name string
	key  *ecdh.PrivateKey
}

func newParty(name string) party {
	GinkgoHelper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	Expect(err).NotTo(HaveOccurred())
	return party{name: name, key: key}
}

func group(name string, need int, parties ...party) envelope.Group {
	members := make([]envelope.Member, len(parties))
	for i, p := range parties {
		members[i] = envelope.Member{Name: p.name, Key: p.key.PublicKey().Bytes()}
	}
	return envelope.Group{Name: name, Need: need, Members: members}
}

var _ = Describe("an envelope", func() {
	header := envelope.Header{Secret: "github-app-key", Version: 1, Policy: "digest"}
	secret := []byte("the private key of the app")
	request := []byte("digest of request 1")

	var (
		alice, bob, carol, aws1, aws2, aws3 party
		executor                            *ecdh.PrivateKey
		sealed                              *envelope.Envelope
	)
	BeforeEach(func() {
		alice, bob, carol = newParty("alice"), newParty("bob"), newParty("carol")
		aws1, aws2, aws3 = newParty("aws1"), newParty("aws2"), newParty("aws3")
		executor = newParty("executor").key
		var err error
		sealed, err = envelope.Seal(header, []envelope.Group{group("people", 1, alice, bob), group("partner", 1, carol), group("clouds", 2, aws1, aws2, aws3)}, secret)
		Expect(err).NotTo(HaveOccurred())
	})
	release := func(from ...party) (released []envelope.Released) {
		GinkgoHelper()
		for _, p := range from {
			share, err := sealed.Release(p.name, p.key, executor.PublicKey().Bytes(), request)
			Expect(err).NotTo(HaveOccurred())
			released = append(released, *share)
		}
		return released
	}

	It("opens with a quorum of every group", func() {
		Expect(sealed.Open(executor, request, release(alice, carol, aws1, aws3))).To(Equal(secret))
		Expect(sealed.Open(executor, request, release(aws2, aws1, carol, bob))).To(Equal(secret))
	})

	It("needs every group, whatever the others give", func() {
		_, err := sealed.Open(executor, request, release(alice, bob, aws1, aws2, aws3))
		Expect(err).To(MatchError(ContainSubstring("group partner has 0 of the 1 shares it needs")))
		_, err = sealed.Open(executor, request, release(alice, carol, aws1))
		Expect(err).To(MatchError(ContainSubstring("group clouds has 1 of the 2 shares it needs")))
	})

	It("does not count a share twice", func() {
		_, err := sealed.Open(executor, request, release(alice, carol, aws1, aws1))
		Expect(err).To(MatchError(ContainSubstring("aws1 gave its share twice")))
	})

	It("names the holder of a wrong share", func() {
		other, err := envelope.Seal(header, []envelope.Group{group("people", 1, alice, bob), group("partner", 1, carol), group("clouds", 2, aws1, aws2, aws3)}, secret)
		Expect(err).NotTo(HaveOccurred())
		wrong, err := other.Release("aws2", aws2.key, executor.PublicKey().Bytes(), request)
		Expect(err).NotTo(HaveOccurred())
		_, err = sealed.Open(executor, request, append(release(alice, carol, aws1), *wrong))
		Expect(err).To(MatchError(ContainSubstring("the share of aws2")))
	})

	It("binds a share to its request and its executor", func() {
		shares := release(alice, carol, aws1, aws2)
		_, err := sealed.Open(executor, []byte("digest of request 2"), shares)
		Expect(err).To(MatchError(ContainSubstring("the share of alice")))
		_, err = sealed.Open(newParty("thief").key, request, shares)
		Expect(err).To(HaveOccurred())
	})

	It("binds everything to its header", func() {
		for _, change := range []func(*envelope.Envelope){
			func(e *envelope.Envelope) { e.Secret = "other" },
			func(e *envelope.Envelope) { e.Version = 2 },
			func(e *envelope.Envelope) { e.Policy = "other" },
			func(e *envelope.Envelope) { e.Groups[2].Need = 1 },
			func(e *envelope.Envelope) { e.Groups = e.Groups[:2] },
		} {
			tampered := *sealed
			tampered.Groups = slices.Clone(sealed.Groups)
			change(&tampered)
			_, err := tampered.Release("alice", alice.key, executor.PublicKey().Bytes(), request)
			Expect(err).To(HaveOccurred())
		}
	})

	It("refuses a holder that has no share, and another's key", func() {
		_, err := sealed.Release("mallory", newParty("mallory").key, executor.PublicKey().Bytes(), request)
		Expect(err).To(MatchError(ContainSubstring("mallory holds no share")))
		_, err = sealed.Release("alice", bob.key, executor.PublicKey().Bytes(), request)
		Expect(err).To(MatchError(ContainSubstring("cannot be opened")))
	})

	It("refuses groups that make no sense", func() {
		for message, groups := range map[string][]envelope.Group{
			"no groups":                   nil,
			"needs 3 of 2":                {group("people", 3, alice, bob)},
			"needs 0 of 1":                {group("people", 0, alice)},
			"alice is in it twice":        {group("people", 1, alice), group("again", 1, alice)},
			"group people is there twice": {group("people", 1, alice), group("people", 1, bob)},
			"the key of alice is another": {group("people", 1, alice, party{name: "bob", key: alice.key})},
		} {
			_, err := envelope.Seal(header, groups, secret)
			Expect(err).To(MatchError(ContainSubstring(message)))
		}
	})

	It("opens for exactly the sets that meet every quorum", func() {
		random := mathrand.New(mathrand.NewPCG(uint64(GinkgoRandomSeed()), 1))
		for round := range 40 {
			var groups []envelope.Group
			members := map[string][]party{}
			for g := range 1 + random.IntN(3) {
				name := fmt.Sprintf("g%d", g)
				for m := range 1 + random.IntN(4) {
					members[name] = append(members[name], newParty(fmt.Sprintf("%s-%d", name, m)))
				}
				groups = append(groups, group(name, 1+random.IntN(len(members[name])), members[name]...))
			}
			var err error
			sealed, err = envelope.Seal(header, groups, secret)
			Expect(err).NotTo(HaveOccurred())
			for range 6 {
				var chosen []party
				meets := true
				for _, g := range groups {
					count := 0
					for _, p := range members[g.Name] {
						if random.IntN(3) > 0 {
							chosen, count = append(chosen, p), count+1
						}
					}
					meets = meets && count >= g.Need
				}
				random.Shuffle(len(chosen), func(i, j int) { chosen[i], chosen[j] = chosen[j], chosen[i] })
				opened, err := sealed.Open(executor, request, release(chosen...))
				if meets {
					Expect(err).NotTo(HaveOccurred(), "round %d", round)
					Expect(opened).To(Equal(secret))
				} else {
					Expect(err).To(HaveOccurred(), "round %d", round)
				}
			}
		}
	})
})
