package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/connection"

	"github.com/flanksource/telltale/pkg/vault/keys/awskms"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/kmsfront"
)

var _ = Describe("the keys of a vault in a pod", func() {
	ctx := context.Background()
	var p *Pod
	BeforeEach(func() { p = &Pod{URL: "https://vault.example", Keys: filepath.Join(GinkgoT().TempDir(), "keys")} })

	It("are made once, for this vault alone to read", func() {
		_, err := p.load(ctx, Key{})
		Expect(err).To(MatchError(os.ErrNotExist))
		first, err := p.ensure(ctx, Key{})
		Expect(err).NotTo(HaveOccurred())
		for _, path := range []string{p.signPath(), p.sharePath()} {
			info, err := os.Stat(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)), path)
		}
		again, err := p.ensure(ctx, Key{})
		Expect(err).NotTo(HaveOccurred())
		Expect(again).To(Equal(first))
	})

	It("are not made again when one is gone, or used when everybody can read them", func() {
		_, err := p.ensure(ctx, Key{})
		Expect(err).NotTo(HaveOccurred())
		Expect(os.Chmod(p.sharePath(), 0o644)).To(Succeed())
		_, err = p.ensure(ctx, Key{})
		Expect(err).To(MatchError(ContainSubstring("everybody on this machine can use")))
		Expect(os.Remove(p.sharePath())).To(Succeed())
		_, err = p.ensure(ctx, Key{})
		Expect(err).To(MatchError(ContainSubstring("without the other key of this vault")))
		Expect(p.sharePath()).NotTo(BeAnExistingFile())
	})

	Describe("with a key that encrypts the one for shares", func() {
		var storage, other Storage
		BeforeEach(func() { storage, other = storageKey(1), storageKey(2) })

		It("never has that on the volume in plain text", func() {
			p.Storage = storage
			first, err := p.ensure(ctx, Key{})
			Expect(err).NotTo(HaveOccurred())
			Expect(p.sharePath()).NotTo(BeAnExistingFile())
			data, err := os.ReadFile(p.sealedPath())
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).To(And(HavePrefix("telltale-sealed-v1:"), Not(ContainSubstring("PRIVATE KEY"))))
			again, err := p.ensure(ctx, Key{})
			Expect(err).NotTo(HaveOccurred())
			Expect(again.share.Equal(first.share)).To(BeTrue())
		})

		It("encrypts one that is there, and keeps it the same", func() {
			before, err := p.ensure(ctx, Key{})
			Expect(err).NotTo(HaveOccurred())
			p.Storage = storage
			after, err := p.ensure(ctx, Key{})
			Expect(err).NotTo(HaveOccurred())
			Expect(after.share.Equal(before.share)).To(BeTrue())
			Expect(p.sharePath()).NotTo(BeAnExistingFile())
			Expect(p.sealedPath()).To(BeARegularFile())
		})

		It("makes no other key when it cannot open the one that is there", func() {
			p.Storage = storage
			_, err := p.ensure(ctx, Key{})
			Expect(err).NotTo(HaveOccurred())
			before, err := os.ReadFile(p.sealedPath())
			Expect(err).NotTo(HaveOccurred())
			p.Storage = other
			_, err = p.ensure(ctx, Key{})
			Expect(err).To(MatchError(ContainSubstring("decrypt " + p.sealedPath())))
			p.Storage = nil
			_, err = p.ensure(ctx, Key{})
			Expect(err).To(MatchError(ContainSubstring("kubernetes.storage does not say with which key")))
			Expect(os.ReadFile(p.sealedPath())).To(Equal(before))
		})
	})

	It("are one on the volume when it signs in a cloud", func() {
		front, end := kmsfront.New()
		DeferCleanup(end)
		Expect(front.Add("k1", "SIGN_VERIFY", "ECC_NIST_P256")).To(Succeed())
		place := &awskms.Place{AWSKMS: connection.AWSKMS{KeyID: "k1", AWSConnection: connection.AWSConnection{Region: "eu-west-1", Endpoint: front.URL}}}
		place.AccessKey.ValueStatic, place.SecretKey.ValueStatic = "a", "b"
		keys, err := p.ensure(ctx, Key{AWSKMS: place})
		Expect(err).NotTo(HaveOccurred())
		Expect(p.signPath()).NotTo(BeAnExistingFile())
		again, err := p.ensure(ctx, Key{AWSKMS: place})
		Expect(err).NotTo(HaveOccurred())
		Expect(again.sign.Public()).To(Equal(keys.sign.Public()))
	})

	It("are in a cloud for a production network", func() {
		s := &Vault{Pod: p}
		Expect(s.permittedPod(ledger.Test)).To(Succeed())
		Expect(s.permittedPod(ledger.Production)).To(MatchError(ContainSubstring("name it as key")))
		s.Key = Key{AWSKMS: &awskms.Place{AWSKMS: connection.AWSKMS{KeyID: "k1"}}}
		Expect(s.permittedPod(ledger.Production)).To(MatchError(ContainSubstring("name it as kubernetes.storage")))
		p.Storage = storageKey(1)
		Expect(s.permittedPod(ledger.Production)).To(MatchError(ContainSubstring("name it as kubernetes.storage")), "a key in a file is none")
		p.Storage = Storage(`{"gcpKMS":{"keyID":"k"}}`)
		Expect(s.permittedPod(ledger.Production)).To(Succeed())
	})

	It("are no setting beside those of a machine", func() {
		s := &Vault{Identity: Identity{Name: "acme/pod", Key: Key{Insecure: &InsecureKey{File: "sign.pem"}}}, Pod: p}
		Expect(s.checkPod()).To(MatchError(ContainSubstring("signs with key.awsKMS or key.gcpKMS")))
		s = &Vault{Attest: "x", Pod: p}
		Expect(s.checkPod()).To(MatchError(ContainSubstring("attest is for a vault on a machine")))
	})
})

// storageKey is one in a file, as only a test has it.
func storageKey(seed byte) Storage {
	GinkgoHelper()
	path := filepath.Join(GinkgoT().TempDir(), "storage")
	Expect(os.WriteFile(path, []byte(base64.URLEncoding.EncodeToString(bytes.Repeat([]byte{seed}, 32))), 0o600)).To(Succeed())
	return Storage(`{"insecure":{"file":"` + path + `"}}`)
}

var _ = Describe("the seed of a ledger", func() {
	ctx := context.Background()
	seed := bytes.Repeat([]byte{7}, 32)
	plain := func() string {
		GinkgoHelper()
		path := filepath.Join(GinkgoT().TempDir(), "ledger.seed")
		Expect(os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(seed)+"\n"), 0o600)).To(Succeed())
		return path
	}
	sealed := func(storage Storage) string {
		GinkgoHelper()
		key, err := storage.Open(ctx, "ledger seed")
		Expect(err).NotTo(HaveOccurred())
		data, err := os.ReadFile(plain())
		Expect(err).NotTo(HaveOccurred())
		text, err := Seal(ctx, key, data)
		Expect(err).NotTo(HaveOccurred())
		Expect(IsSealed(text)).To(BeTrue())
		path := filepath.Join(GinkgoT().TempDir(), "ledger.sealed")
		Expect(os.WriteFile(path, text, 0o600)).To(Succeed())
		return path
	}

	It("is the same whether it is encrypted or not", func() {
		storage := storageKey(1)
		Expect((&Ledger{Seed: plain()}).seed(ctx, ledger.Test)).To(Equal(seed))
		Expect((&Ledger{Seed: sealed(storage), SeedKey: storage}).seed(ctx, ledger.Test)).To(Equal(seed))
	})

	It("is refused where the file and the settings do not agree", func() {
		_, err := (&Ledger{Seed: plain(), SeedKey: storageKey(1)}).seed(ctx, ledger.Test)
		Expect(err).To(MatchError(ContainSubstring("encrypt it with telltale vault seal")))
		_, err = (&Ledger{Seed: sealed(storageKey(1))}).seed(ctx, ledger.Test)
		Expect(err).To(MatchError(ContainSubstring("seedKey does not say with which key")))
		_, err = (&Ledger{Seed: sealed(storageKey(1)), SeedKey: storageKey(2)}).seed(ctx, ledger.Test)
		Expect(err).To(MatchError(ContainSubstring("decrypt ")))
	})

	It("is encrypted in production", func() {
		for _, storage := range []Storage{nil, storageKey(1)} {
			_, err := (&Ledger{Seed: plain(), SeedKey: storage}).seed(ctx, ledger.Production)
			Expect(err).To(MatchError(And(ContainSubstring("--for storage"), ContainSubstring("seedKey"))))
		}
	})

	It("has a key that settings can name", func() {
		path := filepath.Join(GinkgoT().TempDir(), "ledger.yaml")
		Expect(os.WriteFile(path, []byte("organization: acme\nnetwork: n\nseed: s\ndirectory: d\nlisten: ':1'\nseedKey: {gcpKMS: {keyID: k}}\n"), 0o600)).To(Succeed())
		settings, err := Load[Ledger](path)
		Expect(err).NotTo(HaveOccurred())
		Expect([]byte(settings.SeedKey)).To(MatchJSON(`{"gcpKMS":{"keyID":"k"}}`))
		Expect(os.WriteFile(path, []byte("seedKey: {paper: {}}\n"), 0o600)).To(Succeed())
		_, err = Load[Ledger](path)
		Expect(err).To(MatchError(ContainSubstring(`cannot be in "paper"`)))
	})
})
