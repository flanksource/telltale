package provision_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"encoding/json"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/cloud/aws"
	"github.com/flanksource/commons-db/cloud/gcp"
	"github.com/flanksource/commons/http/middlewares/awssigv4"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/provision"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/kmsfront"
)

var _ = Describe("a key for a service in a cloud's key service", func() {
	const (
		role   = "arn:aws:iam::111111111111:role/deploy"
		ring   = "projects/acme/locations/europe-west1/keyRings/telltale"
		member = "serviceAccount:deploy@acme.iam.gserviceaccount.com"
	)
	ctx := context.Background()
	var front *kmsfront.Front
	BeforeEach(func() {
		var end func()
		front, end = kmsfront.New()
		DeferCleanup(end)
	})
	inAWS := func(key provision.CloudKey) *provision.AWSKey {
		GinkgoHelper()
		session, err := aws.NewSession(aws.SessionOptions{Region: "eu-west-1", ServiceEndpoints: map[string]string{aws.ServiceKMS: front.URL, aws.ServiceSTS: front.URL}, Credentials: awssigv4.NewStaticCredentialsProvider(awssigv4.Credentials{AccessKeyID: "a", SecretAccessKey: "b"})})
		Expect(err).NotTo(HaveOccurred())
		return &provision.AWSKey{Session: session, CloudKey: key}
	}
	inGCP := func(key provision.CloudKey) *provision.GCPKey {
		GinkgoHelper()
		kms, err := gcp.NewKMSClient(gcp.Options{Endpoint: front.URL})
		Expect(err).NotTo(HaveOccurred())
		return &provision.GCPKey{KMS: kms, Ring: ring, Poll: time.Millisecond, CloudKey: key}
	}
	// signs checks that the public half is of the key that signs.
	signs := func(made *provision.MadeKey, key crypto.Signer) {
		GinkgoHelper()
		point, err := vault.Point(key.Public())
		Expect(err).NotTo(HaveOccurred())
		Expect(made.SignKey).To(Equal(point))
		digest := make([]byte, 32)
		signature, err := key.Sign(rand.Reader, digest, crypto.SHA256)
		Expect(err).NotTo(HaveOccurred())
		Expect(ecdsa.VerifyASN1(key.Public().(*ecdsa.PublicKey), digest, signature)).To(BeTrue())
	}

	Describe("of AWS", func() {
		key := provision.CloudKey{Name: "acme/deploy", For: provision.ToSign, Allow: []string{role}}

		It("is only shown by a plan, made once, and found again by its name", func() {
			k := inAWS(key)
			plan, err := k.Plan(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(plan.Where).To(Equal("account 111111111111, region eu-west-1"))
			Expect(plan.Steps).To(ContainElements(ContainSubstring("SIGN_VERIFY, ECC_NIST_P256"), "Name it alias/telltale/acme/deploy", "Let "+role+" use it, and nobody else"))
			Expect(front.Calls()).To(Equal([]string{"DescribeKey"}))

			made, err := k.Make(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(front.Calls()).To(Equal([]string{"DescribeKey", "CreateKey", "CreateAlias", "GetPublicKey"}))
			place := *made.Key.AWSKMS
			Expect(place.Region).To(Equal("eu-west-1"))
			place.Endpoint, place.AccessKey.ValueStatic, place.SecretKey.ValueStatic = front.URL, "a", "b"
			signer, err := place.Signer(ctx)
			Expect(err).NotTo(HaveOccurred())
			signs(made, signer)

			front.Calls()
			again, err := k.Make(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(again.SignKey).To(Equal(made.SignKey))
			Expect(front.Calls()).To(Equal([]string{"DescribeKey", "GetPublicKey"}))
			plan, err = k.Plan(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(plan.Steps).To(BeEmpty())
			Expect(plan.ID).To(Equal(made.Key.AWSKMS.KeyID))
		})

		It("can be used by who was allowed, and administered by the account without that", func() {
			_, err := inAWS(key).Make(ctx)
			Expect(err).NotTo(HaveOccurred())
			var policy aws.PolicyDocument
			Expect(json.Unmarshal(front.Key("alias/telltale/acme/deploy").Policy, &policy)).To(Succeed())
			Expect(policy.Statement).To(HaveLen(2))
			Expect(policy.Statement[0].Principal["AWS"]).To(ConsistOf("arn:aws:iam::111111111111:root"))
			Expect(policy.Statement[0].Action).NotTo(ContainElement(Or(Equal("kms:*"), Equal("kms:Sign"), Equal("kms:CreateGrant"), Equal("kms:Decrypt"))))
			Expect(policy.Statement[1].Principal["AWS"]).To(ConsistOf(role))
			Expect(policy.Statement[1].Action).To(ContainElement("kms:Sign"))
		})

		It("has another one of the same owner to store with", func() {
			_, err := inAWS(key).Make(ctx)
			Expect(err).NotTo(HaveOccurred())
			store := key
			store.For = provision.ToStore
			made, err := inAWS(store).Make(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(made.SignKey).To(BeEmpty())
			Expect(front.Key("alias/telltale/acme/deploy-storage")).To(And(HaveField("Usage", "ENCRYPT_DECRYPT"), HaveField("Spec", "SYMMETRIC_DEFAULT")))
		})

		It("is deleted again if it could not get its name", func() {
			front.Refuse("CreateAlias", "AccessDeniedException")
			_, err := inAWS(key).Make(ctx)
			Expect(err).To(MatchError(And(ContainSubstring("name the key alias/telltale/acme/deploy"), ContainSubstring("AccessDenied"))))
			Expect(front.Calls()).To(Equal([]string{"DescribeKey", "CreateKey", "CreateAlias", "ScheduleKeyDeletion"}))
		})

		It("can be one that somebody else made, if it is of the right kind", func() {
			Expect(front.Add("k1", "SIGN_VERIFY", "ECC_NIST_P256")).To(Succeed())
			Expect(front.Add("k2", "SIGN_VERIFY", "RSA_2048")).To(Succeed())
			made, err := inAWS(provision.CloudKey{ID: "k1", For: provision.ToSign}).Make(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(made.SignKey).To(HaveLen(65))
			_, err = inAWS(provision.CloudKey{ID: "k2", For: provision.ToSign}).Plan(ctx)
			Expect(err).To(MatchError(ContainSubstring("it is SIGN_VERIFY of RSA_2048, and has to be SIGN_VERIFY of ECC_NIST_P256")))
			_, err = inAWS(provision.CloudKey{ID: "gone", For: provision.ToSign}).Plan(ctx)
			Expect(err).To(MatchError(ContainSubstring("look for key gone")))
		})

		It("says that somebody may not look", func() {
			front.Refuse("DescribeKey", "AccessDeniedException")
			_, err := inAWS(key).Make(ctx)
			Expect(err).To(MatchError(ContainSubstring("AccessDenied")))
			Expect(front.Calls()).To(Equal([]string{"DescribeKey"}), "it makes no second key when it does not know of the first")
		})
	})

	Describe("of Google Cloud", func() {
		key := provision.CloudKey{Name: "acme/deploy", For: provision.ToSign, Allow: []string{member}}

		It("is only shown by a plan, made once, and found again by its name", func() {
			k := inGCP(key)
			plan, err := k.Plan(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(plan.Where).To(Equal("project acme, location europe-west1"))
			Expect(plan.Notes).To(ContainElement(ContainSubstring("never deletes a key")))
			Expect(front.Calls()).To(Equal([]string{"getCryptoKey"}))

			made, err := k.Make(ctx)
			Expect(err).NotTo(HaveOccurred())
			id := ring + "/cryptoKeys/acme-deploy"
			Expect(made.Key.GCPKMS.KeyID).To(Equal(id + "/cryptoKeyVersions/1"))
			Expect(front.Key(id)).To(HaveField("Level", "HSM"))
			Expect(string(front.Key(id).Policy)).To(And(ContainSubstring(member), ContainSubstring("roles/cloudkms.signerVerifier")))
			place := *made.Key.GCPKMS
			place.Endpoint = front.URL
			signer, err := place.Signer(ctx)
			Expect(err).NotTo(HaveOccurred())
			signs(made, signer)

			front.Calls()
			again, err := k.Make(ctx)
			Expect(err).NotTo(HaveOccurred())
			Expect(again).To(Equal(made))
			Expect(front.Calls()).To(Equal([]string{"getCryptoKey", "getIamPolicy", "getCryptoKeyVersion", "getPublicKey"}))
		})

		It("is refused if one of another kind has its name", func() {
			_, err := inGCP(key).Make(ctx)
			Expect(err).NotTo(HaveOccurred())
			_, err = inGCP(provision.CloudKey{ID: ring + "/cryptoKeys/acme-deploy", For: provision.ToStore}).Plan(ctx)
			Expect(err).To(MatchError(ContainSubstring("has to be for ENCRYPT_DECRYPT")))
		})

		It("says that somebody may not let others use it", func() {
			front.Refuse("setIamPolicy", "PERMISSION_DENIED")
			_, err := inGCP(key).Make(ctx)
			Expect(err).To(MatchError(And(ContainSubstring("let "+member+" use the key"), ContainSubstring("PERMISSION_DENIED"))))
		})
	})

	DescribeTable("is refused before a cloud is asked", func(key provision.CloudKey, why string) {
		_, err := inAWS(key).Plan(ctx)
		Expect(err).To(MatchError(ContainSubstring(why)))
		_, err = inAWS(key).Make(ctx)
		Expect(err).To(HaveOccurred())
		Expect(front.Calls()).To(BeEmpty())
	},
		Entry("without its owner", provision.CloudKey{For: provision.ToSign, Allow: []string{role}}, "organization/name"),
		Entry("with an owner that is a path", provision.CloudKey{Name: "acme/../x", For: provision.ToSign, Allow: []string{role}}, "organization/name"),
		Entry("without anybody who may use it", provision.CloudKey{Name: "acme/deploy", For: provision.ToSign}, "say who may use the key"),
		Entry("for everybody", provision.CloudKey{Name: "acme/deploy", For: provision.ToSign, Allow: []string{"*"}}, "is not the ARN of a role or user"),
		Entry("for nothing", provision.CloudKey{Name: "acme/deploy", Allow: []string{role}}, "signing or storage"),
		Entry("that is there, with somebody new who may use it", provision.CloudKey{ID: "k1", For: provision.ToSign, Allow: []string{role}}, "keeps its name and who may use it"),
	)
})
