package attest_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"os"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
)

func TestAttest(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault attestation")
}

func newAuthority() *authority.Authority {
	GinkgoHelper()
	a, err := authority.New("test")
	Expect(err).NotTo(HaveOccurred())
	return a
}

var _ = Describe("a Nitro document", func() {
	now := time.Now().UTC().Truncate(time.Millisecond)
	pcrs := map[string]string{"4": strings.Repeat("a4", 48), "7": strings.Repeat("a7", 48), "12": strings.Repeat("c2", 48)}
	var (
		root     *authority.Authority
		document attest.Document
	)
	BeforeEach(func() {
		root = newAuthority()
		document = attest.Document{ModuleID: "i-0123456789abcdef0-tpm0000000000000000", At: now, PCRs: pcrs, PublicKey: []byte("key"), UserData: []byte("data"), Nonce: []byte("nonce")}
	})
	verify := func(change func([]byte) []byte) (*attest.Document, error) {
		GinkgoHelper()
		raw, err := root.Nitro(document)
		Expect(err).NotTo(HaveOccurred())
		if change != nil {
			raw = change(raw)
		}
		return attest.Nitro(raw, root.Pool(), attest.Recent(now, 5*time.Minute))
	}

	It("says what runs, and where", func() {
		verified, err := verify(nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(*verified).To(Equal(document))
		Expect(verified.Instance()).To(Equal("i-0123456789abcdef0"))
		Expect(verified.Matches(map[string]string{"4": pcrs["4"], "12": strings.ToUpper(pcrs["12"])})).To(BeTrue())
		Expect(verified.Matches(map[string]string{"4": pcrs["7"]})).To(BeFalse())
		Expect(verified.Matches(map[string]string{"9": pcrs["7"]})).To(BeFalse())
		Expect(verified.Matches(nil)).To(BeFalse())
	})

	It("does not take an enclave's registers for an instance's", func() {
		document.ModuleID, document.Enclave = "i-0123456789abcdef0-enc0123456789abcdef", true
		document.PCRs = map[string]string{"0": strings.Repeat("e0", 48), "4": pcrs["4"], "12": pcrs["12"]}
		verified, err := verify(nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(verified.Matches(map[string]string{"4": pcrs["4"], "12": pcrs["12"]})).To(BeFalse())
		Expect(verified.Matches(map[string]string{"0": strings.Repeat("e0", 48)})).To(BeTrue())
	})

	It("refuses an old one, and one from the future", func() {
		document.At = now.Add(-6 * time.Minute)
		_, err := verify(nil)
		Expect(err).To(MatchError(ContainSubstring("the attestation document is of")))
		document.At = now.Add(2 * time.Minute)
		_, err = verify(nil)
		Expect(err).To(MatchError(ContainSubstring("the attestation document is of")))
	})

	It("refuses another root, and real hardware's root for ours", func() {
		raw, err := root.Nitro(document)
		Expect(err).NotTo(HaveOccurred())
		for _, roots := range []attest.Roots{{Nitro: newAuthority().Pool()}, attest.RealRoots()} {
			_, err = attest.Nitro(raw, roots.Nitro, attest.Recent(now, time.Hour))
			Expect(err).To(MatchError(ContainSubstring("not from a trusted Nitro root")))
		}
	})

	It("refuses a document with one byte changed", func() {
		_, err := verify(func(raw []byte) []byte {
			return bytes.Replace(raw, []byte("nonce"+"\x45"+"nonce"), []byte("nonce"+"\x45"+"nonce"[:4]+"f"), 1)
		})
		Expect(err).To(MatchError(ContainSubstring("signature of the attestation document is wrong")))
	})

	It("refuses a module that does not match its measurements", func() {
		document.ModuleID = "i-0123456789abcdef0-enc0123456789abcdef"
		_, err := verify(nil)
		Expect(err).To(MatchError(ContainSubstring("does not match its measurements")))
	})
})

var _ = Describe("App Attest", func() {
	// The example of Apple's validation guide.
	example := func() attest.AppAttest {
		GinkgoHelper()
		encoded, err := os.ReadFile("testdata/apple-example.b64")
		Expect(err).NotTo(HaveOccurred())
		object, err := base64.StdEncoding.DecodeString(string(encoded))
		Expect(err).NotTo(HaveOccurred())
		return attest.AppAttest{Object: object, AppID: "1234567890.com.example.myapp", ClientDataHash: []byte("example_server_challenge"),
			Development: true, At: time.Date(2026, 4, 21, 0, 0, 0, 0, time.UTC)}
	}

	It("accepts Apple's own example, with Apple's root", func() {
		Expect(attest.Apple(example(), attest.RealRoots().Apple)).To(Succeed())
	})

	DescribeTable("refuses Apple's example with", func(message string, change func(*attest.AppAttest)) {
		a := example()
		change(&a)
		Expect(attest.Apple(a, attest.RealRoots().Apple)).To(MatchError(ContainSubstring(message)))
	},
		Entry("another app", "is not of", func(a *attest.AppAttest) { a.AppID = "1234567890.com.example.other" }),
		Entry("another challenge", "for another challenge", func(a *attest.AppAttest) { a.ClientDataHash = []byte("other") }),
		Entry("an expired certificate", "not from a trusted Apple root", func(a *attest.AppAttest) { a.At = a.At.AddDate(0, 1, 0) }),
		Entry("a distribution that is not ours", "distribution category 1", func(a *attest.AppAttest) { a.Development = false }),
		Entry("a claim to be a Mac", "does not have full security mode", func(a *attest.AppAttest) { a.Mac = true }),
	)

	It("accepts an iPhone before iOS 27 only for tests, since it doesn't say where its app is from", func() {
		root := newAuthority()
		app := authority.App{ID: "TEAM.com.example.vault", ClientDataHash: []byte("keys"), At: time.Now()}
		object, err := root.Apple(app)
		Expect(err).NotTo(HaveOccurred())
		a := attest.AppAttest{Object: object, AppID: app.ID, ClientDataHash: app.ClientDataHash, Development: true, At: app.At}
		Expect(attest.Apple(a, root.Pool())).To(Succeed())
		a.Development = false
		Expect(attest.Apple(a, root.Pool())).To(MatchError(ContainSubstring("iOS 27 or later")))
	})

	It("accepts a Mac with everything on, from a root that is trusted", func() {
		root := newAuthority()
		app := authority.App{ID: "TEAM.com.example.vault", ClientDataHash: []byte("keys"), Mac: true, Category: 6, At: time.Now()}
		object, err := root.Apple(app)
		Expect(err).NotTo(HaveOccurred())
		a := attest.AppAttest{Object: object, AppID: app.ID, ClientDataHash: app.ClientDataHash, Mac: true, At: app.At}
		Expect(attest.Apple(a, root.Pool())).To(Succeed())
		Expect(attest.Apple(a, attest.RealRoots().Apple)).To(MatchError(ContainSubstring("not from a trusted Apple root")))
	})
})

var _ = Describe("the answer of KMS", func() {
	It("opens only with the key it was made for", func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		for _, secret := range [][]byte{bytes.Repeat([]byte{7}, 32), []byte("short")} {
			message, err := authority.CMS(secret, &key.PublicKey)
			Expect(err).NotTo(HaveOccurred())
			Expect(attest.OpenCMS(message, key)).To(Equal(secret))
			other, err := rsa.GenerateKey(rand.Reader, 2048)
			Expect(err).NotTo(HaveOccurred())
			_, err = attest.OpenCMS(message, other)
			Expect(err).To(MatchError(ContainSubstring("is for another key")))
			for cut := range len(message) {
				_, err = attest.OpenCMS(message[:cut], key)
				Expect(err).To(HaveOccurred())
			}
		}
	})
})
