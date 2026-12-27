package join

import (
	"crypto/hmac"
	"encoding/hex"
	"testing"

	"github.com/bwesterb/go-ristretto"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestJoin(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Join")
}

func unhex(text string) []byte {
	GinkgoHelper()
	data, err := hex.DecodeString(text)
	Expect(err).NotTo(HaveOccurred())
	return data
}

func scalar(text string) *ristretto.Scalar {
	GinkgoHelper()
	var s ristretto.Scalar
	return s.SetBytes((*[32]byte)(unhex(text)))
}

// The vectors are those of draft-irtf-cfrg-cpace-14, appendix B.3.
var _ = Describe("CPace over Ristretto255", func() {
	var a, b *exchange
	BeforeEach(func() {
		password, channel, sid := []byte("Password"), unhex("6f630b425f726573706f6e6465720b415f696e69746961746f72"), unhex("7e4b4791d6a8ef019b936c79fb7f2c57")
		Expect(generatorString(password, channel, sid)).To(HaveLen(172))
		Expect(hex.EncodeToString(generator(password, channel, sid).Bytes())).To(Equal("a6fc82c3b8968fbb2e06fee81ca858586dea50d248f0c7ca6a18b0902a30b36b"))
		a = exchangeWith(scalar("da3d23700a9e5699258aef94dc060dfda5ebb61f02a5ea77fad53f4ff0976d08"), password, channel, sid, []byte("ADa"))
		b = exchangeWith(scalar("d2316b454718c35362d83d69df6320f38578ed5984651435e2949762d900b80d"), password, channel, sid, []byte("ADb"))
	})

	It("follows the draft's test vectors", func() {
		Expect(hex.EncodeToString(a.own.Point)).To(Equal("d40fb265a7abeaee7939d91a585fe59f7053f982c296ec413c624c669308f87a"))
		Expect(hex.EncodeToString(b.own.Point)).To(Equal("08bcf6e9777a9c313a3db6daa510f2d398403319c2341bd506a92e672eb7e307"))
		k, err := multiply(&a.secret, b.own.Point)
		Expect(err).NotTo(HaveOccurred())
		Expect(hex.EncodeToString(k)).To(Equal("e22b1ef7788f661478f3cddd4c600774fc0f41e6b711569190ff88fa0e607e09"))
		const isk = "4c5469a16b2364c4b944ebc1a79e51d1674ad47db26e8718154f59faebfaa52d8346f30aa58377117eb20d527f2cbc5c76381f7fd372e89df8239f87f2e02ed1"
		first, err := a.key(b.own, true)
		Expect(err).NotTo(HaveOccurred())
		second, err := b.key(a.own, false)
		Expect(err).NotTo(HaveOccurred())
		Expect([]string{hex.EncodeToString(first), hex.EncodeToString(second)}).To(Equal([]string{isk, isk}))
	})

	It("refuses what is no point, and the identity", func() {
		secret := scalar("7cd0e075fa7955ba52c02759a6c90dbbfc10e6d40aea8d283e407d88cf538a05")
		product, err := multiply(secret, unhex("2c3c6b8c4f3800e7aef6864025b4ed79bd599117e427c41bd47d93d654b4a51c"))
		Expect(err).NotTo(HaveOccurred())
		Expect(hex.EncodeToString(product)).To(Equal("7c13645fe790a468f62c39beb7388e541d8405d1ade69d1778c5fe3e7f6b600e"))
		for _, wrong := range [][]byte{unhex("2b3c6b8c4f3800e7aef6864025b4ed79bd599117e427c41bd47d93d654b4a51c"), make([]byte, 32), nil, make([]byte, 31)} {
			_, err := multiply(secret, wrong)
			Expect(err).To(MatchError(errPeer))
		}
	})

	DescribeTable("gives other tags when anything differs", func(password, channel string, data []byte) {
		sid := newSession()
		one, two := newExchange([]byte("harbor violin"), []byte("acme"), sid, nil), newExchange([]byte(password), []byte(channel), sid, nil)
		seen := one.own
		seen.Data = data
		first, err := one.key(two.own, true)
		Expect(err).NotTo(HaveOccurred())
		second, err := two.key(seen, false)
		Expect(err).NotTo(HaveOccurred())
		same := password == "harbor violin" && channel == "acme" && data == nil
		Expect(hmac.Equal(tag(first, sid, one.own), tag(second, sid, one.own))).To(Equal(same))
	},
		Entry("nothing", "harbor violin", "acme", nil),
		Entry("the words", "harbor copper", "acme", nil),
		Entry("what it is for", "harbor violin", "partner", nil),
		Entry("the data on the way", "harbor violin", "acme", []byte("x")),
	)
})
