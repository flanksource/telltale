package service

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/kmsfront"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/network"
)

func written(value any) string {
	GinkgoHelper()
	data, err := json.Marshal(value)
	Expect(err).NotTo(HaveOccurred())
	path := filepath.Join(GinkgoT().TempDir(), "file.json")
	Expect(os.WriteFile(path, data, 0o600)).To(Succeed())
	return path
}

var _ = Describe("a key in a cloud's key service", func() {
	const gcpKey = "projects/acme/locations/europe-west1/keyRings/vault/cryptoKeys/deploy"
	ctx := context.Background()
	var front *kmsfront.Front
	read := func(key string) *Key {
		GinkgoHelper()
		path := filepath.Join(GinkgoT().TempDir(), "job.yaml")
		Expect(os.WriteFile(path, []byte("name: acme/deploy\nnetwork: n.yaml\ndirectory: d\nkey: "+key+"\n"), 0o600)).To(Succeed())
		person, err := Load[Person](path)
		Expect(err).NotTo(HaveOccurred())
		return &person.Key
	}
	post := func(path, body string) {
		GinkgoHelper()
		response, err := http.Post(front.URL+"/v1/"+path, "application/json", strings.NewReader(body))
		Expect(err).NotTo(HaveOccurred())
		Expect(response.Body.Close()).To(Succeed())
		Expect(response.StatusCode).To(Equal(http.StatusOK))
	}
	aws := func(id string) string {
		return fmt.Sprintf("{awsKMS: {keyID: %s, region: eu-west-1, endpoint: %q, accessKey: {value: a}, secretKey: {value: b}}}", id, front.URL)
	}
	gcp := func(id string) string { return fmt.Sprintf("{gcpKMS: {keyID: %s, endpoint: %q}}", id, front.URL) }

	BeforeEach(func() {
		var end func()
		front, end = kmsfront.New()
		DeferCleanup(end)
	})

	signs := func(key *Key) {
		GinkgoHelper()
		keys, err := key.Open(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(keys.Share == nil).To(BeTrue())
		digest := sha256.Sum256([]byte("a statement"))
		signature, err := keys.Sign.Sign(rand.Reader, digest[:], crypto.SHA256)
		Expect(err).NotTo(HaveOccurred())
		Expect(ecdsa.VerifyASN1(keys.Sign.Public().(*ecdsa.PublicKey), digest[:], signature)).To(BeTrue())
	}

	It("signs in AWS KMS", func() {
		Expect(front.Add("k1", "SIGN_VERIFY", "ECC_NIST_P256")).To(Succeed())
		signs(read(aws("k1")))
		Expect(front.Calls()).To(Equal([]string{"GetPublicKey", "Sign"}))
	})

	It("signs in Google Cloud KMS", func() {
		post(filepath.Dir(gcpKey)+"?cryptoKeyId=deploy", `{"purpose":"ASYMMETRIC_SIGN","versionTemplate":{"algorithm":"EC_SIGN_P256_SHA256","protectionLevel":"HSM"}}`)
		front.Calls()
		signs(read(gcp(gcpKey + "/cryptoKeyVersions/1")))
		Expect(front.Calls()).To(Equal([]string{"getPublicKey", "asymmetricSign"}))
		_, err := read(gcp(gcpKey)).Open(ctx, "")
		Expect(err).To(MatchError(ContainSubstring("such as " + gcpKey + "/cryptoKeyVersions/1")))
	})

	DescribeTable("is refused before it is used", func(spec string) {
		Expect(front.Add("k1", "SIGN_VERIFY", spec)).To(Succeed())
		_, err := read(aws("k1")).Open(ctx, "")
		Expect(err).To(MatchError(And(ContainSubstring("key k1"), ContainSubstring("P-256 (ECC_NIST_P256"))))
	},
		Entry("of another curve", "ECC_NIST_P384"),
		Entry("of RSA", "RSA_2048"),
	)

	It("says which key could not be used, and why", func() {
		Expect(front.Add("k1", "SIGN_VERIFY", "ECC_NIST_P256")).To(Succeed())
		_, err := read(aws("gone")).Open(ctx, "")
		Expect(err).To(MatchError(And(ContainSubstring("read the public half of key gone"), ContainSubstring("NotFoundException"))))
		keys, err := read(aws("k1")).Open(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		front.Refuse("Sign", "AccessDeniedException")
		_, err = keys.Sign.Sign(rand.Reader, make([]byte, 32), crypto.SHA256)
		Expect(err).To(MatchError(And(ContainSubstring("sign with key k1"), ContainSubstring("AccessDeniedException"))))
		_, err = keys.Sign.Sign(rand.Reader, make([]byte, 48), crypto.SHA384)
		Expect(err).To(MatchError(ContainSubstring("signs SHA-256")))
	})

	It("signs once to read for an hour, and once for each statement", func() {
		o := network.Start(ctx, "acme")
		Expect(front.Add("k1", "SIGN_VERIFY", "ECC_NIST_P256")).To(Succeed())
		key := read(aws("k1"))
		keys, err := key.Open(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		point, err := keys.Point()
		Expect(err).NotTo(HaveOccurred())
		draft, err := client.Enrol(o.Admin, vault.Member{Organization: "acme", Name: "deploy", Role: vault.RoleRequester, SignKey: point})
		Expect(err).NotTo(HaveOccurred())
		Expect(draft.Record(ctx, o.Admin)).To(Succeed())

		job := Identity{Name: "acme/deploy", Key: *key, Member: written(draft.Signed), Network: written(o.Network), Directory: GinkgoT().TempDir()}
		node, _, err := job.Open(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		front.Calls()
		for range 20 {
			_, err := node.Sync(ctx)
			Expect(err).NotTo(HaveOccurred())
		}
		Expect(front.Calls()).To(Equal([]string{"Sign"}))
	})

	It("is the only kind that a service has in production, beside those of people", func() {
		made, err := NewKeys{In: InFiles, Directory: GinkgoT().TempDir()}.Make()
		Expect(err).NotTo(HaveOccurred())
		begun, err := client.Begin{Environment: ledger.Production, Genesis: vault.Genesis{Organization: "acme", Need: 1, Admins: []vault.Admin{{Name: "admin", Key: made.SignKey}}}, Seed: ledger.NewSeed(), Now: time.Now()}.Make()
		Expect(err).NotTo(HaveOccurred())
		admin := Identity{Name: "acme/admin", Key: made.Key, Network: written(vault.Network{Organizations: []vault.Organization{*begun}}), Directory: GinkgoT().TempDir()}
		_, _, err = admin.Open(ctx, "")
		Expect(err).To(MatchError(And(ContainSubstring("a production network takes no key that is a plain file"), ContainSubstring("awsKMS or gcpKMS"))))
	})

	It("needs its ID", func() {
		path := filepath.Join(GinkgoT().TempDir(), "job.yaml")
		Expect(os.WriteFile(path, []byte("name: a\nkey: {awsKMS: {region: eu-west-1}}\n"), 0o600)).To(Succeed())
		_, err := Load[Person](path)
		Expect(err).To(MatchError(ContainSubstring("key.awsKMS needs its keyID")))
	})
})
