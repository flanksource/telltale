package envelope_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/envelope"
)

var _ = Describe("an envelope of shares that sign", func() {
	digest := sha256.Sum256([]byte("a note"))
	request := []byte("offer 1")
	var (
		alice, bob, executor party
		key                  *rsa.PrivateKey
		sealed               *envelope.Envelope
	)
	BeforeEach(func() {
		alice, bob, executor = newParty("alice"), newParty("bob"), newParty("executor")
		var err error
		key, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		sealed, err = envelope.SealKey(envelope.Header{Secret: "app", Version: 1, Policy: "digest"}, []envelope.Group{group("team", 2, alice, bob)}, key)
		Expect(err).NotTo(HaveOccurred())
	})
	give := func(p party) envelope.Released {
		GinkgoHelper()
		released, err := sealed.Sign(p.name, p.key, executor.key.PublicKey().Bytes(), request, [][sha256.Size]byte{digest})
		Expect(err).NotTo(HaveOccurred())
		return *released
	}

	It("gives an ordinary signature, of what all of them signed and nothing else", func() {
		signing, err := sealed.Signing(executor.key, request, []envelope.Released{give(alice), give(bob)})
		Expect(err).NotTo(HaveOccurred())
		signature, err := signing.Signature(digest)
		Expect(err).NotTo(HaveOccurred())
		Expect(rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature)).To(Succeed())
		_, err = signing.Signature(sha256.Sum256([]byte("another")))
		Expect(err).To(MatchError("not every holder signed that"))
	})

	It("is bound to the request and the executor", func() {
		released := []envelope.Released{give(alice), give(bob)}
		_, err := sealed.Signing(executor.key, []byte("offer 2"), released)
		Expect(err).To(MatchError(ContainSubstring("cannot be opened")))
		_, err = sealed.Signing(alice.key, request, released)
		Expect(err).To(MatchError(ContainSubstring("cannot be opened")))
	})

	// With a modulus of somebody's choice, what a share signs could tell the share.
	It("opens no share beside another public key", func() {
		other, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		sealed.PublicKey, err = x509.MarshalPKIXPublicKey(&other.PublicKey)
		Expect(err).NotTo(HaveOccurred())
		_, err = sealed.Sign("alice", alice.key, executor.key.PublicKey().Bytes(), request, [][sha256.Size]byte{digest})
		Expect(err).To(MatchError(ContainSubstring("the share of alice cannot be opened")))
	})

	It("takes one group, of whom two or more sign", func() {
		_, err := envelope.SealKey(sealed.Header, []envelope.Group{group("acme", 2, alice, bob), group("other", 1, executor)}, key)
		Expect(err).To(MatchError(ContainSubstring("takes one group")))
		_, err = envelope.SealKey(sealed.Header, []envelope.Group{group("team", 1, alice, bob)}, key)
		Expect(err).To(MatchError(ContainSubstring("each holder has the whole key")))
	})
})
