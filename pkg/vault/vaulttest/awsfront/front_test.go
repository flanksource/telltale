package awsfront_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	trailtypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	ststypes "github.com/aws/aws-sdk-go-v2/service/sts/types"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/awsfront"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/ministack"
)

func TestFront(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Emulated AWS")
}

const (
	account = "111122223333"
	role    = "arn:aws:iam::" + account + ":role/vault"
	machine = "i-0123456789abcdef0"
	access  = "ASIAVAULT0000000001"
)

var pcrs = map[string]string{"4": strings.Repeat("a4", 48), "12": strings.Repeat("c2", 48)}

// device is the front's hypervisor for one machine.
type device struct{ url string }

func (d device) Attest(ctx context.Context, claims attest.Claims) ([]byte, error) {
	body, err := json.Marshal(claims)
	if err != nil {
		return nil, err
	}
	response, err := http.Post(d.url+"/front/attest?machine="+machine, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	var document bytes.Buffer
	_, err = document.ReadFrom(response.Body)
	return document.Bytes(), err
}

var _ = Describe("the emulated AWS", Ordered, func() {
	ctx := context.Background()
	var (
		front *awsfront.Front
		key   string
		vault aws.Config
	)
	BeforeAll(func() {
		emulator, err := ministack.Start(ctx)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(emulator.Stop)
		front, err = awsfront.New(emulator.URL)
		Expect(err).NotTo(HaveOccurred())
		front.Federate(account)
		DeferCleanup(front.Close)
		front.Launch(awsfront.Machine{ID: machine, Account: account, Role: role, PCRs: pcrs}, access)
		vault = front.Config(access)

		policy := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"%s"},"Action":"kms:DeriveSharedSecret","Resource":"*","Condition":{"StringEqualsIgnoreCase":{"kms:RecipientAttestation:NitroTPMPCR4":"%s","kms:RecipientAttestation:NitroTPMPCR12":"%s"}}}]}`, role, pcrs["4"], pcrs["12"])
		created, err := kms.NewFromConfig(front.Config(account)).CreateKey(ctx, &kms.CreateKeyInput{KeySpec: kmstypes.KeySpecEccNistP256, KeyUsage: kmstypes.KeyUsageTypeKeyAgreement, Policy: &policy, BypassPolicyLockoutSafetyCheck: true})
		Expect(err).NotTo(HaveOccurred())
		key = *created.KeyMetadata.Arn
	})

	It("derives a secret only for a machine that runs what the key's policy says", func() {
		client := kms.NewFromConfig(vault)
		public, err := attest.ReadKMSKey(ctx, client, key)
		Expect(err).NotTo(HaveOccurred())
		sealed, err := envelope.SealTo(public.Bytes(), []byte("info"), []byte("a share"))
		Expect(err).NotTo(HaveOccurred())
		held := &attest.KMSKey{Context: ctx, Client: client, ID: key, Machine: device{front.URL}, Public: public}
		Expect(envelope.OpenWith(held, []byte("info"), sealed)).To(Equal([]byte("a share")))

		front.Reboot(machine, map[string]string{"4": strings.Repeat("bb", 48), "12": pcrs["12"]})
		_, err = envelope.OpenWith(held, []byte("info"), sealed)
		Expect(err).To(MatchError(ContainSubstring("AccessDeniedException")))
		front.Reboot(machine, pcrs)

		// The role alone, without attestation, is not enough.
		_, err = client.DeriveSharedSecret(ctx, &kms.DeriveSharedSecretInput{KeyId: &key, KeyAgreementAlgorithm: kmstypes.KeyAgreementAlgorithmSpecEcdh, PublicKey: []byte{1}})
		Expect(err).To(MatchError(ContainSubstring("AccessDeniedException")))
	})

	It("signs who a machine is, for one challenge", func() {
		token, err := sts.NewFromConfig(vault).GetWebIdentityToken(ctx, &sts.GetWebIdentityTokenInput{Audience: []string{"observer"}, SigningAlgorithm: aws.String("ES384"), DurationSeconds: aws.Int32(300),
			Tags: []ststypes.Tag{{Key: aws.String(attest.NonceTag), Value: aws.String("abc")}}})
		Expect(err).NotTo(HaveOccurred())
		network := certificatePool(front.WebRoot())
		tokens, err := attest.NewTokens(front.Issuer, "observer", network)
		Expect(err).NotTo(HaveOccurred())
		Expect(tokens.Verify(*token.WebIdentityToken, "abc")).To(Equal(&attest.Identity{Account: account, Role: role, Instance: "arn:aws:ec2:us-east-1:" + account + ":instance/" + machine}))
		_, err = tokens.Verify(*token.WebIdentityToken, "other")
		Expect(err).To(MatchError(ContainSubstring("not for this challenge")))
	})

	It("shows its own events and MiniStack's, with who did it and how", func() {
		config := front.Config(account)
		secrets := secretsmanager.NewFromConfig(config)
		created, err := secrets.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: aws.String("canary"), SecretString: aws.String("nobody reads this")})
		Expect(err).NotTo(HaveOccurred())
		_, err = secrets.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: created.ARN}, func(o *secretsmanager.Options) { o.AppID = "probe-123" })
		Expect(err).NotTo(HaveOccurred())
		find := func(name string) (texts []string) {
			found, err := cloudtrail.NewFromConfig(config).LookupEvents(ctx, &cloudtrail.LookupEventsInput{LookupAttributes: []trailtypes.LookupAttribute{{AttributeKey: trailtypes.LookupAttributeKeyEventName, AttributeValue: &name}}})
			Expect(err).NotTo(HaveOccurred())
			for _, event := range found.Events {
				texts = append(texts, *event.CloudTrailEvent)
			}
			return texts
		}
		Eventually(func() []string { return find("GetSecretValue") }).Should(ContainElement(And(ContainSubstring("probe-123"), ContainSubstring(*created.ARN))))
		Expect(find("DeriveSharedSecret")).To(ContainElement(And(ContainSubstring(pcrs["4"]), ContainSubstring(machine+"-tpm"))))
		GinkgoWriter.Println(find("GetSecretValue"))
		front.Silence(true)
		Expect(find("GetSecretValue")).To(BeEmpty())
		front.Silence(false)
	})

	It("writes digests that say which came before, and list the log files with every call", func() {
		_, err := front.S3(account).CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("acme-logs"), ObjectLockEnabledForBucket: aws.Bool(true)})
		Expect(err).NotTo(HaveOccurred())
		trail := awsfront.Trail{Account: account, Name: "vault", Bucket: "acme-logs"}
		_, err = front.Digest(ctx, trail, time.Now().Add(-time.Hour))
		Expect(err).NotTo(HaveOccurred())
		// Digests end at whole seconds, and the calls above were just now.
		object, err := front.Digest(ctx, trail, time.Now().Add(time.Second))
		Expect(err).NotTo(HaveOccurred())
		stored, err := front.S3(account).HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("acme-logs"), Key: &object})
		Expect(err).NotTo(HaveOccurred())
		Expect(stored.Metadata).To(HaveKey("signature"))

		var digest struct {
			Previous string `json:"previousDigestS3Object"`
			Files    []struct {
				Object string `json:"s3Object"`
				Hash   string `json:"hashValue"`
			} `json:"logFiles"`
		}
		Expect(json.Unmarshal(unpack(ctx, front, object), &digest)).To(Succeed())
		Expect(digest.Previous).NotTo(BeEmpty())
		Expect(digest.Files).To(HaveLen(1))
		log := unpack(ctx, front, digest.Files[0].Object)
		Expect(fmt.Sprintf("%x", sha256.Sum256(log))).To(Equal(digest.Files[0].Hash))
		// Those of MiniStack and of the front, each once, and none of the bucket's own objects.
		Expect(string(log)).To(And(ContainSubstring("probe-123"), ContainSubstring("DeriveSharedSecret"), Not(ContainSubstring("PutObject"))))
	})

	It("logs what is done to IAM in us-east-1 alone", func() {
		id := front.Happens(account, awsfront.Happening{Region: "eu-west-1", Source: "iam.amazonaws.com", Name: "AttachRolePolicy", At: time.Now()})
		shown := func(region string) (ids []string) {
			config := front.Config(account)
			config.Region = region
			found, err := cloudtrail.NewFromConfig(config).LookupEvents(ctx, &cloudtrail.LookupEventsInput{LookupAttributes: []trailtypes.LookupAttribute{{AttributeKey: trailtypes.LookupAttributeKeyEventName, AttributeValue: aws.String("AttachRolePolicy")}}})
			Expect(err).NotTo(HaveOccurred())
			for _, event := range found.Events {
				ids = append(ids, *event.EventId)
			}
			return ids
		}
		Expect(shown("eu-west-1")).To(BeEmpty())
		Expect(shown("us-east-1")).To(Equal([]string{id}))
	})
})
