package threshold_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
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

	sign := func(shares [][]byte, index int) threshold.Partial {
		GinkgoHelper()
		return threshold.Partial{Index: index, Value: must(threshold.Sign(&key.PublicKey, shares[index-1], digest))}
	}

	It("makes the very signature that the whole key makes, with any quorum", func() {
		want := must(rsa.SignPKCS1v15(nil, key, crypto.SHA256, digest[:]))
		for _, q := range []threshold.Quorum{{Need: 2, Members: 2}, {Need: 2, Members: 3}, {Need: 3, Members: 5}} {
			shares := must(threshold.Split(key, q))
			for chosen := range 1 << q.Members {
				var partials []threshold.Partial
				for i := range q.Members {
					if chosen>>i&1 == 1 {
						partials = append(partials, sign(shares, i+1))
					}
				}
				signature, err := threshold.Combine(&key.PublicKey, q, partials, digest)
				if len(partials) < q.Need {
					Expect(err).To(MatchError(ContainSubstring("partial signatures it needs")))
					continue
				}
				Expect(err).NotTo(HaveOccurred())
				Expect(signature).To(Equal(want))
			}
		}
	})

	// Too few can't get a signature by saying that fewer are needed, either.
	It("makes no signature of too few, whatever they say is needed", func() {
		shares := must(threshold.Split(key, threshold.Quorum{Need: 3, Members: 3}))
		partials := []threshold.Partial{sign(shares, 1), sign(shares, 2)}
		_, err := threshold.Combine(&key.PublicKey, threshold.Quorum{Need: 2, Members: 3}, partials, digest)
		Expect(err).To(HaveOccurred())
		for _, p := range partials {
			p.Value[3] = 2 // The low byte of how many are needed.
		}
		_, err = threshold.Combine(&key.PublicKey, threshold.Quorum{Need: 2, Members: 3}, partials, digest)
		Expect(err).To(MatchError(ContainSubstring("no valid signature")))
	})

	It("works with the most members", func() {
		q := threshold.Quorum{Need: threshold.MostMembers, Members: threshold.MostMembers}
		shares := must(threshold.Split(key, q))
		var partials []threshold.Partial
		for i := range threshold.MostMembers {
			partials = append(partials, sign(shares, i+1))
		}
		must(threshold.Combine(&key.PublicKey, q, partials, digest))
	})

	It("finds a partial signature that is wrong, of something else, or there twice", func() {
		q := threshold.Quorum{Need: 2, Members: 3}
		shares := must(threshold.Split(key, q))
		first, second := sign(shares, 1), sign(shares, 2)
		combine := func(index int, value []byte) error {
			_, err := threshold.Combine(&key.PublicKey, q, []threshold.Partial{first, {Index: index, Value: value}}, digest)
			return err
		}
		Expect(combine(2, second.Value)).To(Succeed())
		Expect(combine(1, first.Value)).To(MatchError(ContainSubstring("signed twice")))
		Expect(combine(3, second.Value)).To(MatchError(ContainSubstring("says that it is of member 2")))
		Expect(combine(4, second.Value)).To(MatchError(ContainSubstring("there is no member")))
		other := must(threshold.Sign(&key.PublicKey, shares[1], sha256.Sum256([]byte("I am another"))))
		Expect(combine(2, other)).To(MatchError(ContainSubstring("at least one of them is wrong")))
		Expect(combine(2, make([]byte, 1000))).To(MatchError(ContainSubstring("too long")))
		zero, prime := append([]byte{}, second.Value[:8]...), append([]byte{}, second.Value[:8]...)
		zero[6], zero[7] = 0, 1
		prime[6], prime[7] = 0, 128
		for _, value := range [][]byte{nil, {0}, second.Value[:20], append(zero, 0), append(prime, key.Primes[0].Bytes()...)} {
			Expect(combine(2, value)).NotTo(Succeed())
		}
	})

	It("refuses a quorum of one, whose share would be the key", func() {
		_, err := threshold.Split(key, threshold.Quorum{Need: 1, Members: 3})
		Expect(err).To(MatchError(ContainSubstring("each holder has the whole key")))
		for _, q := range []threshold.Quorum{{Need: 3, Members: 2}, {Need: 2, Members: threshold.MostMembers + 1}} {
			_, err := threshold.Split(key, q)
			Expect(err).To(HaveOccurred())
		}
	})

	It("refuses keys that it cannot use", func() {
		_, err := threshold.Split(must(rsa.GenerateKey(rand.Reader, 1024)), threshold.Quorum{Need: 2, Members: 2})
		Expect(err).To(MatchError(ContainSubstring("1024 bits")))
		odd := *key
		odd.E = 3
		Expect(threshold.CheckKey(&odd.PublicKey)).To(MatchError(ContainSubstring("exponent 3")))
	})
})
