package envelope_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/secret/keeper"
	"github.com/flanksource/telltale/pkg/vault/envelope"
)

var _ keeper.Keeper = (*envelope.Keeper)(nil)

var _ = Describe("a keeper with a device's key", func() {
	ctx := context.Background()
	var key *ecdh.PrivateKey
	var k *envelope.Keeper
	BeforeEach(func() {
		var err error
		key, err = ecdh.P256().GenerateKey(rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		k = &envelope.Keeper{Key: key, Purpose: "secrets"}
	})

	It("opens what it encrypted, which never looks the same", func() {
		first, err := k.Encrypt(ctx, []byte("a data key"))
		Expect(err).NotTo(HaveOccurred())
		second, err := k.Encrypt(ctx, []byte("a data key"))
		Expect(err).NotTo(HaveOccurred())
		Expect(first).NotTo(Equal(second))
		Expect(first).NotTo(ContainSubstring("a data key"))
		Expect(k.Decrypt(ctx, first)).To(Equal([]byte("a data key")))
	})

	It("refuses what somebody made from its public half", func() {
		public := key.PublicKey().Bytes()
		forged, err := envelope.SealTo(public, []byte("telltale vault keeper v1 secrets"), []byte("mine"))
		Expect(err).NotTo(HaveOccurred())
		mallory, err := ecdh.P256().GenerateKey(rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		own, err := (&envelope.Keeper{Key: posing{mallory, key.PublicKey()}, Purpose: "secrets"}).Encrypt(ctx, []byte("mine"))
		Expect(err).NotTo(HaveOccurred())
		for _, wrong := range [][]byte{forged, append([]byte{1}, forged...), own, nil, {1}} {
			_, err := k.Decrypt(ctx, wrong)
			Expect(err).To(HaveOccurred())
		}
	})

	It("refuses what was changed, or is for something else", func() {
		sealed, err := k.Encrypt(ctx, []byte("a data key"))
		Expect(err).NotTo(HaveOccurred())
		for i := range sealed {
			changed := bytes.Clone(sealed)
			changed[i] ^= 1
			_, err := k.Decrypt(ctx, changed)
			Expect(err).To(HaveOccurred())
		}
		_, err = (&envelope.Keeper{Key: key, Purpose: "tokens"}).Decrypt(ctx, sealed)
		Expect(err).To(MatchError(ContainSubstring("did not encrypt that")))
	})
})

// posing has the public half of somebody else's key.
type posing struct {
	*ecdh.PrivateKey
	public *ecdh.PublicKey
}

func (p posing) PublicKey() *ecdh.PublicKey { return p.public }
