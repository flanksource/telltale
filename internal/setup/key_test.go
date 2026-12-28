package setup_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/commons-db/cloud/gcp"

	"github.com/flanksource/telltale/internal/setup"
	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/provision"
	"github.com/flanksource/telltale/pkg/vault/service"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/kmsfront"
)

var _ = Describe("a key in a cloud, from setup", func() {
	const role = "arn:aws:iam::111111111111:role/ledger"
	ctx := context.Background()
	var (
		w     *world
		token string
		front *kmsfront.Front
		input setup.KeyInput
	)
	BeforeEach(func() {
		var end func()
		front, end = kmsfront.New()
		DeferCleanup(end)
		for name, value := range map[string]string{
			"AWS_ENDPOINT_URL": front.URL, "AWS_ACCESS_KEY_ID": "a", "AWS_SECRET_ACCESS_KEY": "b", "AWS_SESSION_TOKEN": "", "AWS_PROFILE": "",
			"AWS_REGION": "eu-west-1", "AWS_CONFIG_FILE": "/dev/null", "AWS_SHARED_CREDENTIALS_FILE": "/dev/null",
		} {
			GinkgoT().Setenv(name, value)
		}
		// It needs no cluster.
		w = open(nil)
		w.Clouds.GCP = func(context.Context) (*gcp.KMSClient, error) {
			return gcp.NewKMSClient(gcp.Options{Endpoint: front.URL})
		}
		token = w.signedIn()
		input = setup.KeyInput{In: provision.InAWSKMS, Name: "acme/ledger", For: "storage", Allow: []string{" " + role, ""}, Region: "eu-west-1"}
	})
	made := func() *setup.CloudKey {
		GinkgoHelper()
		plan, err := w.PlanKey(ctx, token, input)
		Expect(err).NotTo(HaveOccurred())
		id, err := w.Apply(ctx, token, plan.ID)
		Expect(err).NotTo(HaveOccurred())
		run := w.ended(token, id)
		Expect(run.State).To(Equal("done"), run.Error)
		return run.Result.Key
	}

	It("is made only once its plan is applied, and found again", func() {
		plan, err := w.PlanKey(ctx, token, input)
		Expect(err).NotTo(HaveOccurred())
		Expect(plan.Steps[0]).To(ContainSubstring("in account 111111111111, region eu-west-1"))
		Expect(plan.Steps).To(ContainElement("Let " + role + " use it, and nobody else"))
		Expect(plan.Manifests).To(BeEmpty())
		Expect(front.Calls()).NotTo(ContainElement("CreateKey"))

		first := made()
		Expect(first).To(And(HaveField("In", "aws-kms"), HaveField("Region", "eu-west-1"), HaveField("KeyID", HavePrefix("arn:aws:kms:")), HaveField("SignKey", BeEmpty())))
		Expect(front.Calls()).To(ContainElement("CreateKey"))
		Expect(made()).To(Equal(first))
		Expect(front.Calls()).NotTo(ContainElement("CreateKey"))
	})

	It("can be one to sign with, in Google Cloud", func() {
		input = setup.KeyInput{In: provision.InGCPKMS, Name: "acme/deploy", For: "signing", Allow: []string{"serviceAccount:d@acme.iam.gserviceaccount.com"}, KeyRing: "projects/acme/locations/europe-west1/keyRings/telltale"}
		Expect(made()).To(And(HaveField("In", "gcp-kms"), HaveField("KeyID", HaveSuffix("/cryptoKeys/acme-deploy/cryptoKeyVersions/1")), HaveField("SignKey", HaveLen(65))))
	})

	It("says so when the server may not make it, before and while it does", func() {
		front.Refuse("DescribeKey", "AccessDeniedException")
		_, err := w.PlanKey(ctx, token, input)
		Expect(err).To(problem(http.StatusConflict, "", "AccessDenied"))
		front.Refuse("DescribeKey", "")
		front.Refuse("CreateKey", "AccessDeniedException")
		plan, err := w.PlanKey(ctx, token, input)
		Expect(err).NotTo(HaveOccurred())
		id, err := w.Apply(ctx, token, plan.ID)
		Expect(err).NotTo(HaveOccurred())
		run := w.ended(token, id)
		Expect(run.State).To(Equal("failed"))
		Expect(run.Error).To(ContainSubstring("AccessDenied"))
		Expect(run.Result.Key).To(BeNil())
	})

	DescribeTable("is refused before a cloud is asked", func(change func(*setup.KeyInput), want string) {
		change(&input)
		_, err := w.PlanKey(ctx, token, input)
		Expect(err).To(problem(http.StatusBadRequest, "", want))
		Expect(front.Calls()).To(BeEmpty())
	},
		Entry("without anybody to use it", func(in *setup.KeyInput) { in.Allow = []string{" "} }, "who may use the key"),
		Entry("for everybody", func(in *setup.KeyInput) { in.Allow = []string{"*"} }, "is not the ARN"),
		Entry("for something else", func(in *setup.KeyInput) { in.For = "fun" }, "signing or storage"),
		Entry("in Google Cloud without its ring", func(in *setup.KeyInput) { in.In = provision.InGCPKMS }, "key ring"),
	)

	It("needs a session, and a cloud that is known", func() {
		_, err := w.PlanKey(ctx, "guess", input)
		Expect(err).To(problem(http.StatusUnauthorized, "", "code"))
		input.In = "paper"
		_, err = w.PlanKey(ctx, token, input)
		Expect(err).To(problem(http.StatusBadRequest, "in", "aws-kms or gcp-kms"))
	})

	Describe("for the seed of a ledger", func() {
		var organization setup.VaultInput
		BeforeEach(func() {
			w = open(&cluster{})
			token = w.signedIn()
			key, err := service.NewKeys{In: service.InFiles, Directory: filepath.Join(GinkgoT().TempDir(), "keys")}.Make()
			Expect(err).NotTo(HaveOccurred())
			organization = setup.VaultInput{Organization: "acme", Environment: "production", Need: 1, LedgerURL: "https://ledger.example.com", Administrators: []setup.VaultAdmin{{Name: "alice", Key: base64.StdEncoding.EncodeToString(key.SignKey)}}}
		})

		It("is needed in production, and has to work", func() {
			_, err := w.PlanVault(ctx, token, organization)
			Expect(err).To(problem(http.StatusBadRequest, "seedKey.keyId", "production ledger needs a key"))
			organization.SeedKey = &setup.CloudKey{In: provision.InAWSKMS, KeyID: "gone", Region: "eu-west-1"}
			_, err = w.PlanVault(ctx, token, organization)
			Expect(err).To(problem(http.StatusBadRequest, "seedKey.keyId", "can't use the key"))
			organization.SeedKey.In = "paper"
			_, err = w.PlanVault(ctx, token, organization)
			Expect(err).To(problem(http.StatusBadRequest, "seedKey.in", "aws-kms or gcp-kms"))
		})

		It("leaves only an encrypted seed in the cluster, which is of the ledger that the network trusts", func() {
			organization.SeedKey = made()
			plan, err := w.PlanVault(ctx, token, organization)
			Expect(err).NotTo(HaveOccurred())
			Expect(plan.Steps[0]).To(ContainSubstring("encrypted by the key " + organization.SeedKey.KeyID))
			Expect(text(plan)).To(And(ContainSubstring("never delete the key"), ContainSubstring("vault.ledger.serviceAccount.annotations")))
			id, err := w.Apply(ctx, token, plan.ID)
			Expect(err).NotTo(HaveOccurred())
			Expect(w.ended(token, id).State).To(Equal("done"))

			stored := w.cluster.has("Secret/telltale-vault-seed").Object["stringData"].(map[string]any)["ledger.seed"].(string)
			Expect(service.IsSealed([]byte(stored))).To(BeTrue())
			files := w.cluster.has("ConfigMap/telltale-vault-setup").Object["data"].(map[string]any)
			var settings service.Ledger
			Expect(yaml.UnmarshalStrict([]byte(files["ledger.yaml"].(string)), &settings)).To(Succeed())
			Expect([]byte(settings.SeedKey)).To(MatchJSON(`{"awsKMS":{"keyID":"` + organization.SeedKey.KeyID + `","region":"eu-west-1"}}`))

			place, _, err := provision.StorageKey(provision.InAWSKMS, organization.SeedKey.KeyID, "eu-west-1")
			Expect(err).NotTo(HaveOccurred())
			opened, err := place.Open(ctx, service.SeedPurpose)
			Expect(err).NotTo(HaveOccurred())
			sealed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.TrimPrefix(stored, "telltale-sealed-v1:")))
			Expect(err).NotTo(HaveOccurred())
			plain, err := opened.Decrypt(ctx, sealed)
			Expect(err).NotTo(HaveOccurred())
			seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(plain)))
			Expect(err).NotTo(HaveOccurred())
			var network vault.Network
			Expect(yaml.Unmarshal([]byte(files["network.yaml"].(string)), &network)).To(Succeed())
			key, err := ledger.Key(network.Organizations[0].Ledger.Origin, seed)
			Expect(err).NotTo(HaveOccurred())
			Expect(key).To(Equal(network.Organizations[0].Ledger.Key))
			Expect(stored).NotTo(ContainSubstring(strings.TrimSpace(string(plain))))
		})
	})
})
