package proof_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/proof"
)

func TestProof(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Device proofs")
}

var _ = Describe("a proof", func() {
	now := time.Unix(1_800_000_000, 0)
	request := proof.Request{Method: "POST", URL: "https://broker.example.com/access/grants", Token: "token"}
	var key *ecdsa.PrivateKey
	BeforeEach(func() {
		var err error
		key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
	})
	// jwk is the public key as a real proof has it.
	jwk := func() map[string]any {
		GinkgoHelper()
		made, err := proof.New(key, request, now)
		Expect(err).NotTo(HaveOccurred())
		token, _, err := jwt.NewParser().ParseUnverified(made, jwt.MapClaims{})
		Expect(err).NotTo(HaveOccurred())
		return token.Header["jwk"].(map[string]any)
	}

	It("names the device, and differs each time", func() {
		first, err := proof.New(key, request, now)
		Expect(err).NotTo(HaveOccurred())
		second, err := proof.New(key, request, now)
		Expect(err).NotTo(HaveOccurred())
		one, err := proof.Check([]string{first}, request, now)
		Expect(err).NotTo(HaveOccurred())
		two, err := proof.Check([]string{second}, request, now)
		Expect(err).NotTo(HaveOccurred())
		device, err := proof.Device(&key.PublicKey)
		Expect(err).NotTo(HaveOccurred())
		Expect([]string{one.Device, two.Device}).To(HaveEach(device))
		Expect(one.ID).NotTo(Equal(two.ID))
		Expect(one.Expires).To(Equal(now.Add(proof.Leeway)))
	})

	DescribeTable("is for one request", func(change func(*proof.Request), later time.Duration, why string) {
		made, err := proof.New(key, request, now)
		Expect(err).NotTo(HaveOccurred())
		other := request
		change(&other)
		_, err = proof.Check([]string{made}, other, now.Add(later))
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("by its method", func(r *proof.Request) { r.Method = "GET" }, time.Duration(0), "another request"),
		Entry("by its address", func(r *proof.Request) { r.URL += "/x" }, time.Duration(0), "another request"),
		Entry("by its token", func(r *proof.Request) { r.Token = "stolen" }, time.Duration(0), "another token"),
		Entry("not later", func(*proof.Request) {}, proof.Leeway+time.Second, "another time"),
		Entry("not sooner", func(*proof.Request) {}, -proof.Leeway-time.Second, "another time"),
	)

	It("can be for a request without a token, and is then for no other", func() {
		without := request
		without.Token = ""
		bare, err := proof.New(key, without, now)
		Expect(err).NotTo(HaveOccurred())
		Expect(proof.Check([]string{bare}, without, now)).NotTo(BeNil())
		Expect(proof.Check([]string{bare}, request, now)).Error().To(MatchError(ContainSubstring("another token")))
		made, err := proof.New(key, request, now)
		Expect(err).NotTo(HaveOccurred())
		Expect(proof.Check([]string{made}, without, now)).Error().To(MatchError(ContainSubstring("another token")))
	})

	It("is needed once", func() {
		made, err := proof.New(key, request, now)
		Expect(err).NotTo(HaveOccurred())
		for _, proofs := range [][]string{nil, {made, made}, {""}, {made + "x"}} {
			Expect(proof.Check(proofs, request, now)).Error().To(HaveOccurred())
		}
	})

	DescribeTable("cannot be forged", func(forge func(token *jwt.Token) any, why string) {
		token := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{})
		token.Header["typ"], token.Header["jwk"] = "dpop+jwt", jwk()
		made, err := token.SignedString(forge(token))
		Expect(err).NotTo(HaveOccurred())
		Expect(proof.Check([]string{made}, request, now)).Error().To(MatchError(ContainSubstring(why)))
	},
		Entry("with the key of another", func(*jwt.Token) any {
			other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			return other
		}, "signature is invalid"),
		Entry("without a signature", func(t *jwt.Token) any {
			t.Method, t.Header["alg"] = jwt.SigningMethodNone, "none"
			return jwt.UnsafeAllowNoneSignatureType
		}, "signing method none is invalid"),
		Entry("with a shared secret", func(t *jwt.Token) any {
			t.Method, t.Header["alg"] = jwt.SigningMethodHS256, "HS256"
			return []byte("x")
		}, "signing method HS256 is invalid"),
		Entry("from another kind of token", func(t *jwt.Token) any { t.Header["typ"] = "JWT"; return key }, "another kind"),
		Entry("without a key", func(t *jwt.Token) any { delete(t.Header, "jwk"); return key }, "public P-256 key"),
		Entry("with a private key in it", func(t *jwt.Token) any { t.Header["jwk"].(map[string]any)["d"] = "x"; return key }, "public P-256 key"),
		Entry("with a key off the curve", func(t *jwt.Token) any {
			jwk := t.Header["jwk"].(map[string]any)
			jwk["y"] = jwk["x"]
			return key
		}, "P256"),
	)

	It("needs a P-256 key", func() {
		other, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		Expect(proof.New(other, request, now)).Error().To(MatchError(ContainSubstring("must be P-256")))
	})
})
