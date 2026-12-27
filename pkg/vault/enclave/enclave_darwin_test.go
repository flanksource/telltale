package enclave_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"os/exec"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/envelope"
)

func TestEnclave(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Secure Enclave")
}

var _ = Describe("a key in the Secure Enclave", Ordered, func() {
	var pair *enclave.Pair
	BeforeAll(func() {
		build := exec.Command("swift", "build", "--package-path", "../../../clients/apple", "--scratch-path", "../../../.tmp/swift")
		output, err := build.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
		helper, err := filepath.Abs("../../../.tmp/swift/debug/telltale-enclave")
		Expect(err).NotTo(HaveOccurred())
		// Without Touch ID, since nobody is there to touch it.
		pair, err = enclave.Create(enclave.Helper(helper), enclave.Service)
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
