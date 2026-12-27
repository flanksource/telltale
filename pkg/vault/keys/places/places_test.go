package places_test

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/keys"
	"github.com/flanksource/telltale/pkg/vault/keys/awskms"
	"github.com/flanksource/telltale/pkg/vault/keys/azurekeyvault"
	"github.com/flanksource/telltale/pkg/vault/keys/gcpkms"
	"github.com/flanksource/telltale/pkg/vault/keys/insecure"
	"github.com/flanksource/telltale/pkg/vault/keys/places"
)

func TestPlaces(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Places of keys")
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

func read(text string) (keys.Place, error) {
	GinkgoHelper()
	return places.All.Read(must(yaml.YAMLToJSONStrict([]byte(text))))
}

func file(content string) string {
	GinkgoHelper()
	path := filepath.Join(GinkgoT().TempDir(), "key")
	Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
	return path
}

// broken encrypts, and then cannot decrypt.
type broken struct{ *keeper.Local }

func (broken) Validate() error                                       { return nil }
func (b broken) Open(context.Context, string) (keeper.Keeper, error) { return b, nil }
func (broken) Decrypt(context.Context, []byte) ([]byte, error) {
	return nil, errors.New("AccessDeniedException")
}

var _ = Describe("the key of a hub", func() {
	ctx := context.Background()

	It("can be in a file, for tests", func() {
		place := must(read("insecure: {file: " + file(base64.URLEncoding.EncodeToString(make([]byte, 32))+"\n") + "}"))
		k := must(keys.Open(ctx, place, "secrets"))
		Expect(k.Decrypt(ctx, must(k.Encrypt(ctx, []byte("a data key"))))).To(Equal([]byte("a data key")))
	})

	It("can be in a cloud's key service, set up as a commons-db connection is", func() {
		aws := must(read("awsKMS: {keyID: alias/hub, region: eu-west-1, assumeRole: 'arn:aws:iam::111111111111:role/hub', accessKey: {value: a}}")).(*awskms.Place)
		Expect([]string{aws.KeyID, aws.Region, aws.AssumeRole, aws.AccessKey.ValueStatic}).To(Equal([]string{"alias/hub", "eu-west-1", "arn:aws:iam::111111111111:role/hub", "a"}))
		Expect(must(read("gcpKMS: {keyID: projects/p/locations/l/keyRings/r/cryptoKeys/k}")).(*gcpkms.Place).KeyID).To(Equal("projects/p/locations/l/keyRings/r/cryptoKeys/k"))
		azure := must(read("azureKeyVault: {keyID: 'https://hub.vault.azure.net/keys/k', tenantID: t}")).(*azurekeyvault.Place)
		Expect([]string{azure.KeyID, azure.TenantID}).To(Equal([]string{"https://hub.vault.azure.net/keys/k", "t"}))
	})

	DescribeTable("is refused by its settings alone", func(text, why string) {
		_, err := read(text)
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("nowhere", "{}", "not 0: give one of awsKMS, azureKeyVault, enclave, gcpKMS, insecure"),
		Entry("in two places", "{enclave: {file: a}, insecure: {file: b}}", "not 2"),
		Entry("in an unknown place", "tpm: {file: a}", `a key cannot be in "tpm"`),
		Entry("with a setting that nobody knows", "enclave: {path: a}", `enclave: json: unknown field "path"`),
		Entry("in an enclave without its file", "enclave: {}", "enclave: it needs the file"),
		Entry("in a file without its name", "insecure: {}", "insecure: it needs the file"),
		Entry("on AWS without its ID", "awsKMS: {region: eu-west-1}", "awsKMS: it needs a keyID"),
		Entry("on GCP without its ID", "gcpKMS: {}", "gcpKMS: it needs a keyID"),
		Entry("on Azure without its ID", "azureKeyVault: {}", "azureKeyVault: it needs a keyID"),
	)

	DescribeTable("is refused before anything depends on it", func(place keys.Place, purpose, why string) {
		_, err := keys.Open(ctx, place, purpose)
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("without a purpose", broken{}, "", "a key needs a purpose"),
		Entry("if it encrypts and does not decrypt", broken{keeper.NewLocal([32]byte{})}, "secrets", "try the key for secrets: AccessDeniedException"),
		Entry("if its file is not there", &insecure.Place{File: "/nowhere"}, "secrets", "no such file"),
		Entry("at a private address of AWS that others could listen to", must(read("awsKMS: {keyID: alias/hub, region: test-1, endpoint: 'http://kms.internal', accessKey: {value: a}, secretKey: {value: b}}")), "secrets", "http://kms.internal"),
	)
})
