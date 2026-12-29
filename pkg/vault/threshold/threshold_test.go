package threshold_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"math/big"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/threshold"
)

func TestThreshold(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Threshold signatures")
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

var _ = Describe("a split RSA key", func() {
	digest := sha256.Sum256([]byte("I am this App"))
	var key *rsa.PrivateKey
	BeforeEach(func() { key = must(rsa.GenerateKey(rand.Reader, 2048)) })

	sign := func(shares [][][]byte, group, index int) threshold.Partial {
		GinkgoHelper()
		return threshold.Partial{Group: group, Index: index, Value: must(threshold.Sign(&key.PublicKey, shares[group][index-1], digest))}
	}

	It("makes the very signature that the whole key makes, with any quorum", func() {
		want := must(rsa.SignPKCS1v15(nil, key, crypto.SHA256, digest[:]))
		for _, g := range []threshold.Group{{Need: 1, Members: 1}, {Need: 1, Members: 3}, {Need: 2, Members: 3}, {Need: 3, Members: 3}, {Need: 3, Members: 5}} {
			shares := must(threshold.Split(key, []threshold.Group{g}))
			for chosen := range 1 << g.Members {
				var partials []threshold.Partial
				for i := range g.Members {
					if chosen>>i&1 == 1 {
						partials = append(partials, sign(shares, 0, i+1))
					}
				}
				signature, err := threshold.Combine(&key.PublicKey, []threshold.Group{g}, partials, digest)
				if len(partials) < g.Need {
					Expect(err).To(MatchError(ContainSubstring("partial signatures it needs")))
					continue
				}
				Expect(err).NotTo(HaveOccurred())
				Expect(signature).To(Equal(want))
			}
		}
	})

	It("needs a quorum of every group, whatever their sizes", func() {
		groups := []threshold.Group{{Need: 1, Members: 2}, {Need: 2, Members: 4}, {Need: 1, Members: 1}}
		shares := must(threshold.Split(key, groups))
		partials := []threshold.Partial{sign(shares, 2, 1), sign(shares, 1, 4), sign(shares, 0, 2), sign(shares, 1, 2)}
		Expect(threshold.Combine(&key.PublicKey, groups, partials, digest)).To(Equal(must(rsa.SignPKCS1v15(nil, key, crypto.SHA256, digest[:]))))
		for i := range partials {
			_, err := threshold.Combine(&key.PublicKey, groups, append(append([]threshold.Partial{}, partials[:i]...), partials[i+1:]...), digest)
			Expect(err).To(MatchError(ContainSubstring("partial signatures it needs")))
		}
	})

	It("works with the most members", func() {
		groups := []threshold.Group{{Need: threshold.MostMembers, Members: threshold.MostMembers}}
		shares := must(threshold.Split(key, groups))
		var partials []threshold.Partial
		for i := range threshold.MostMembers {
			partials = append(partials, sign(shares, 0, i+1))
		}
		must(threshold.Combine(&key.PublicKey, groups, partials, digest))
		_, err := threshold.Split(key, []threshold.Group{{Need: 1, Members: threshold.MostMembers + 1}})
		Expect(err).To(HaveOccurred())
	})

	It("finds a partial signature that is wrong, of something else, or there twice", func() {
		groups := []threshold.Group{{Need: 2, Members: 3}}
		shares := must(threshold.Split(key, groups))
		first, second := sign(shares, 0, 1), sign(shares, 0, 2)
		combine := func(p threshold.Partial) error {
			_, err := threshold.Combine(&key.PublicKey, groups, []threshold.Partial{first, p}, digest)
			return err
		}
		Expect(combine(second)).To(Succeed())
		Expect(combine(first)).To(MatchError(ContainSubstring("signed twice")))
		moved := second
		moved.Index = 3
		Expect(combine(moved)).To(MatchError(ContainSubstring("at least one of them is wrong")))
		other := must(threshold.Sign(&key.PublicKey, shares[0][1], sha256.Sum256([]byte("I am another"))))
		Expect(combine(threshold.Partial{Index: 2, Value: other})).To(MatchError(ContainSubstring("at least one of them is wrong")))
		for _, value := range [][]byte{nil, {0}, key.N.Bytes(), key.Primes[0].Bytes()} {
			Expect(combine(threshold.Partial{Index: 2, Value: value})).NotTo(Succeed())
		}
		Expect(combine(threshold.Partial{Index: 4, Value: second.Value})).To(MatchError(ContainSubstring("there is no member")))
	})

	It("gives shares that tell nothing by their length or by small factors", func() {
		groups := []threshold.Group{{Need: 2, Members: 3}, {Need: 1, Members: 2}}
		shares := must(threshold.Split(key, groups))
		for _, group := range shares {
			for _, share := range group {
				Expect(share).To(HaveLen(len(shares[0][0])))
			}
		}
		// Without the factorial in the constant term, the share at 3 would have the
		// remainder of the key by 3.
		for range 20 {
			third := new(big.Int).SetBytes(must(threshold.Split(key, groups))[0][2])
			Expect(third.Mod(third, big.NewInt(3)).Sign()).To(BeZero())
		}
	})

	It("refuses keys that it cannot use", func() {
		_, err := threshold.Split(must(rsa.GenerateKey(rand.Reader, 1024)), []threshold.Group{{Need: 1, Members: 1}})
		Expect(err).To(MatchError(ContainSubstring("1024 bits")))
		odd := *key
		odd.E = 3
		Expect(threshold.CheckKey(&odd.PublicKey)).To(MatchError(ContainSubstring("exponent 3")))
	})
})
