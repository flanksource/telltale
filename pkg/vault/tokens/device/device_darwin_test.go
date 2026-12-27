package device_test

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/secret/keeper"
	"github.com/flanksource/commons-db/secret/keeper/jwtissuer"

	"github.com/flanksource/telltale/pkg/vault/enclave"
	"github.com/flanksource/telltale/pkg/vault/tokens/device"
)

func TestDevice(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Tokens of a Mac")
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

var _ = Describe("a token issuer with a key in the Secure Enclave of a Mac", func() {
	It("signs tokens that others can check", func(ctx SpecContext) {
		output, err := exec.CommandContext(ctx, "swift", "build", "--package-path", "../../../../clients/apple", "--scratch-path", "../../../../.tmp/swift").CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
		helper := enclave.Helper(must(filepath.Abs("../../../../.tmp/swift/debug/telltale-enclave")))
		path := filepath.Join(GinkgoT().TempDir(), "key")
		Expect(device.Make(helper, path, enclave.Service)).To(Succeed())
		Expect(device.Make(helper, path, enclave.Service)).To(MatchError(ContainSubstring("file exists")))

		signer := must(device.Open(path, "sign in"))
		issuer := must(jwtissuer.New(jwtissuer.Options{Issuer: "https://mac.example.com", Signer: signer}))
		token := must(issuer.Issue(ctx, keeper.TokenRequest{Subject: "deploy", Audience: "sts.amazonaws.com", Lifetime: time.Minute}))
		_, err = jwt.Parse(token.Value, func(*jwt.Token) (any, error) { return signer.Public(), nil }, jwt.WithValidMethods([]string{"ES256"}), jwt.WithAudience("sts.amazonaws.com"))
		Expect(err).NotTo(HaveOccurred())
	})
})
