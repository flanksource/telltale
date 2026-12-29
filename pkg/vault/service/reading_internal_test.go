package service

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
)

var _ = Describe("the reading hour of a person", func() {
	var identity Identity
	BeforeEach(func() {
		folder := GinkgoT().TempDir()
		identity.Directory = folder
		private, err := ecdh.P256().GenerateKey(rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		helper := filepath.Join(folder, "helper")
		answer := `{"key":"YmxvYg==","publicKey":"` + base64.StdEncoding.EncodeToString(private.PublicKey().Bytes()) + `"}`
		Expect(os.WriteFile(helper, []byte("#!/bin/sh\nwhile IFS= read -r line; do echo '"+answer+"'; done\n"), 0o700)).To(Succeed())
		GinkgoT().Setenv("TELLTALE_ENCLAVE", helper)
	})

	It("is kept where only its owner reads it, until it is locked", func() {
		_, none, err := (&readingKey{path: identity.readingPath()}).Load()
		Expect(err).NotTo(HaveOccurred())
		Expect(none).To(BeNil())
		first := &readingKey{path: identity.readingPath()}
		made, err := first.New()
		Expect(err).NotTo(HaveOccurred())
		reading := &vault.Reading{Key: []byte("point"), From: 1, Until: 2, Signature: []byte("signed")}
		Expect(first.Save(reading)).To(Succeed())
		info, err := os.Stat(identity.readingPath())
		Expect(err).NotTo(HaveOccurred())
		Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))

		key, kept, err := (&readingKey{path: identity.readingPath()}).Load()
		Expect(err).NotTo(HaveOccurred())
		Expect(kept).To(Equal(reading))
		Expect(key.Public()).To(Equal(made.Public()))

		Expect(identity.Lock()).To(BeTrue())
		Expect(identity.Lock()).To(BeFalse())
		Expect(identity.readingPath()).NotTo(BeAnExistingFile())
	})

	It("says how to get rid of a damaged one", func() {
		Expect(os.WriteFile(identity.readingPath(), []byte("{"), 0o600)).To(Succeed())
		_, _, err := (&readingKey{path: identity.readingPath()}).Load()
		Expect(err).To(MatchError(ContainSubstring("telltale vault lock")))
	})
})
