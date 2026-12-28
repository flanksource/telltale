package service

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("the keys of a vault in a pod", func() {
	var p *Pod
	BeforeEach(func() { p = &Pod{URL: "https://vault.example", Keys: filepath.Join(GinkgoT().TempDir(), "keys")} })

	It("are made once, for this vault alone to read", func() {
		_, err := p.load()
		Expect(err).To(MatchError(os.ErrNotExist))
		first, err := p.ensure()
		Expect(err).NotTo(HaveOccurred())
		for _, path := range []string{p.signPath(), p.sharePath()} {
			info, err := os.Stat(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)), path)
		}
		again, err := p.ensure()
		Expect(err).NotTo(HaveOccurred())
		Expect(again).To(Equal(first))
	})

	It("are not made again when one is gone, or used when everybody can read them", func() {
		_, err := p.ensure()
		Expect(err).NotTo(HaveOccurred())
		Expect(os.Chmod(p.sharePath(), 0o644)).To(Succeed())
		_, err = p.ensure()
		Expect(err).To(MatchError(ContainSubstring("everybody on this machine can use")))
		Expect(os.Remove(p.sharePath())).To(Succeed())
		_, err = p.ensure()
		Expect(err).To(MatchError(ContainSubstring("without the other key of this vault")))
		Expect(p.sharePath()).NotTo(BeAnExistingFile())
	})

	It("are no setting beside those of a machine", func() {
		s := &Vault{Identity: Identity{Name: "acme/pod", Key: Key{Insecure: &InsecureKey{File: "sign.pem"}}}, Pod: p}
		Expect(s.checkPod()).To(MatchError(ContainSubstring("key and attest are for a vault on a machine")))
	})
})
