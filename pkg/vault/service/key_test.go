package service

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/keychain"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/keychaintest"
)

var _ = Describe("where a key is", func() {
	load := func(settings string) (*Person, error) {
		GinkgoHelper()
		path := filepath.Join(GinkgoT().TempDir(), "identity.yaml")
		Expect(os.WriteFile(path, []byte("name: acme/alice\nnetwork: network.yaml\ndirectory: ledgers\n"+settings), 0o600)).To(Succeed())
		return Load[Person](path)
	}

	BeforeEach(func() {
		before := keychain.Items
		DeferCleanup(func() { keychain.Items = before })
		keychain.Items = keychaintest.Folder(GinkgoT().TempDir())
	})

	DescribeTable("is refused", func(settings, why string) {
		_, err := load(settings)
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("as the path of earlier versions", "key: keys/sign.pem", "telltale vault keys --in keychain --from"),
		Entry("as the enclave setting of earlier versions", "enclave: keys/enclave.json", "key: {enclave: {file: …}}"),
		Entry("as the share setting of earlier versions", "key: {insecure: {file: a}}\nshare: keys/share.pem", "a part of key now"),
		Entry("in no place", "key: {}", "says 0"),
		Entry("in two places", "key: {keychain: {item: a}, insecure: {file: b}}", "says 2"),
		Entry("in an unknown place", "key: {paper: {}}", `unknown field "paper"`),
		Entry("without its file", "key: {enclave: {}}", "needs its file"),
		Entry("without its item", "key: {keychain: {}}", "needs its item"),
	)

	It("says how to make one where there is none", func() {
		person, err := load("")
		Expect(err).NotTo(HaveOccurred())
		_, _, err = person.Open(context.Background(), "")
		Expect(err).To(MatchError(ContainSubstring("telltale vault keys makes keys")))
	})

	It("moves from files into the keychain as the same key", func() {
		directory := GinkgoT().TempDir()
		files, err := NewKeys{In: InFiles, Directory: directory}.Make()
		Expect(err).NotTo(HaveOccurred())
		moved, err := NewKeys{In: InKeychain, Directory: "alice", From: directory}.Make()
		Expect(err).NotTo(HaveOccurred())
		Expect([][]byte{moved.SignKey, moved.ShareKey}).To(Equal([][]byte{files.SignKey, files.ShareKey}))

		keys, err := moved.Key.Open(context.Background(), "")
		Expect(err).NotTo(HaveOccurred())
		Expect(keys.Point()).To(Equal(files.SignKey))
		other, err := ecdh.P256().GenerateKey(rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		plain, err := files.Key.Open(context.Background(), "")
		Expect(err).NotTo(HaveOccurred())
		expected, err := plain.Share.ECDH(other.PublicKey())
		Expect(err).NotTo(HaveOccurred())
		Expect(keys.Share.ECDH(other.PublicKey())).To(Equal(expected))
	})

	It("moves an administrator who has no share key", func() {
		directory := GinkgoT().TempDir()
		files, err := NewKeys{In: InFiles, Directory: directory}.Make()
		Expect(err).NotTo(HaveOccurred())
		Expect(os.Remove(files.Key.Insecure.Share)).To(Succeed())
		moved, err := NewKeys{In: InKeychain, Directory: "alice", From: directory}.Make()
		Expect(err).NotTo(HaveOccurred())
		Expect(moved.ShareKey).To(BeNil())
		keys, err := moved.Key.Open(context.Background(), "")
		Expect(err).NotTo(HaveOccurred())
		// A nil key of a type would pass for one that is there.
		Expect(keys.Share == nil).To(BeTrue())
	})

	It("never quotes an item of the keychain that it cannot read", func() {
		Expect(keychain.Items.Set("alice", base64.StdEncoding.EncodeToString([]byte("a password")))).To(Succeed())
		_, err := (&Key{Keychain: &KeychainKey{Item: "alice"}}).Open(context.Background(), "")
		Expect(err).To(MatchError(And(ContainSubstring("was not made by telltale"), Not(ContainSubstring("YSBw")))))
	})
})
