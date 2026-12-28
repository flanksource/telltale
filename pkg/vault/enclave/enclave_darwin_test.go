package enclave_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"os/exec"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/envelope"
)

var _ = Describe("a key in the Secure Enclave", Ordered, func() {
	var pair *enclave.Pair
	BeforeAll(func() {
		build := exec.Command("swift", "build", "--package-path", "../../../clients/apple", "--scratch-path", "../../../.tmp/swift")
		output, err := build.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
		helper, err := filepath.Abs("../../../.tmp/swift/debug/telltale-enclave")
		Expect(err).NotTo(HaveOccurred())
		GinkgoT().Setenv("TELLTALE_ENCLAVE", helper)
		// Without Touch ID, since nobody is there to touch it.
		pair, err = enclave.Create(enclave.Service)
		Expect(err).NotTo(HaveOccurred())
	})

	It("signs what Go verifies", func() {
		signer, err := enclave.NewSigner(pair.Sign)
		Expect(err).NotTo(HaveOccurred())
		digest := sha256.Sum256([]byte("a statement"))
		signature, err := signer.Sign(rand.Reader, digest[:], crypto.SHA256)
		Expect(err).NotTo(HaveOccurred())
		Expect(ecdsa.VerifyASN1(signer.Public().(*ecdsa.PublicKey), digest[:], signature)).To(BeTrue())
	})

	It("says that a damaged key is of no use", func() {
		damaged := pair.Sign
		damaged.Blob = append([]byte(nil), damaged.Blob...)
		damaged.Blob[len(damaged.Blob)-1] ^= 1
		signer, err := enclave.NewSigner(damaged)
		Expect(err).NotTo(HaveOccurred())
		digest := sha256.Sum256(nil)
		_, err = signer.Sign(rand.Reader, digest[:], crypto.SHA256)
		Expect(err).To(MatchError(&enclave.Error{Code: enclave.Unusable}))
	})

	It("opens what Go sealed, with HPKE", func() {
		key, err := enclave.NewExchanger(pair.Share)
		Expect(err).NotTo(HaveOccurred())
		sealed, err := envelope.SealTo(key.PublicKey().Bytes(), []byte("info"), []byte("a share"))
		Expect(err).NotTo(HaveOccurred())
		Expect(envelope.OpenWith(key, []byte("info"), sealed)).To(Equal([]byte("a share")))
		_, err = envelope.OpenWith(key, []byte("other"), sealed)
		Expect(err).To(HaveOccurred())
	})
})
