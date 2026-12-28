package enclave_test

import (
	"errors"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/enclave"
)

var _ = Describe("finding telltale-enclave on a Mac", func() {
	BeforeEach(func() { GinkgoT().Setenv("TELLTALE_ENCLAVE", "") })

	It("takes the one in PATH, and says how to get it where there is none", func() {
		folder := GinkgoT().TempDir()
		GinkgoT().Setenv("PATH", folder)
		if _, err := os.Stat("/Applications/Telltale vault.app"); errors.Is(err, os.ErrNotExist) {
			_, err := enclave.Find()
			Expect(err).To(MatchError(ContainSubstring("brew install flanksource/tap/telltale")))
		}
		path := filepath.Join(folder, "telltale-enclave")
		Expect(os.WriteFile(path, nil, 0o700)).To(Succeed())
		Expect(enclave.Find()).To(Equal(path))
	})

	It("prefers the one next to the program", func() {
		self, err := os.Executable()
		Expect(err).NotTo(HaveOccurred())
		self, err = filepath.EvalSymlinks(self)
		Expect(err).NotTo(HaveOccurred())
		path := filepath.Join(filepath.Dir(self), "telltale-enclave")
		Expect(os.WriteFile(path, nil, 0o700)).To(Succeed())
		DeferCleanup(func() error { return os.Remove(path) })
		Expect(enclave.Find()).To(Equal(path))
	})
})
