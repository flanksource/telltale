package device_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/keys"
	"github.com/flanksource/telltale/pkg/vault/keys/device"
)

func TestDevice(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Key in a Mac")
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

var _ = Describe("a key in the Secure Enclave of a Mac", func() {
	It("encrypts for a service, and opens only what it encrypted itself", func(ctx SpecContext) {
		output, err := exec.CommandContext(ctx, "swift", "build", "--package-path", "../../../../clients/apple", "--scratch-path", "../../../../.tmp/swift").CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
		helper := enclave.Helper(must(filepath.Abs("../../../../.tmp/swift/debug/telltale-enclave")))
		directory := GinkgoT().TempDir()
		place, other, failed := &device.Place{File: filepath.Join(directory, "key")}, &device.Place{File: filepath.Join(directory, "other")}, &device.Place{File: filepath.Join(directory, "failed")}
		Expect(place.Make(helper)).To(Succeed())
		Expect(place.Make(helper)).To(MatchError(ContainSubstring("file exists")))

		sealed := must(must(keys.Open(ctx, place, "secrets")).Encrypt(ctx, []byte("a data key")))
		Expect(must(keys.Open(ctx, place, "secrets")).Decrypt(ctx, sealed)).To(Equal([]byte("a data key")))

		Expect(other.Make(helper)).To(Succeed())
		_, err = must(keys.Open(ctx, other, "secrets")).Decrypt(ctx, sealed)
		Expect(err).To(MatchError(ContainSubstring("did not encrypt that")))

		Expect(failed.Make("/nowhere/telltale-enclave")).NotTo(Succeed())
		Expect(failed.File).NotTo(BeAnExistingFile())
	})
})
