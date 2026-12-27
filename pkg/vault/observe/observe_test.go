package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/awsfront"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/awsfront/memory"
)

func TestObserve(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault observer")
}

const (
	account = "111122223333"
	home    = "eu-west-1"
	bucket  = "vault-logs"
	canary  = "arn:aws:secretsmanager:eu-west-1:" + account + ":secret:backup-root-key-AbCdEf"
	day     = 24 * time.Hour
)

var release = map[string]string{"4": strings.Repeat("a4", 48), "12": strings.Repeat("c2", 48)}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

// scene is a vault in an account, and an observer of it.
type scene struct {
	ctx      context.Context
	front    *awsfront.Front
	config   aws.Config
	observer *Observer
	member   *vault.Enrolled
	trust    *policy.Trust
	state    *vault.State
	target   *target
}

func newScene(enrolled time.Time) *scene {
	GinkgoHelper()
	upstream := httptest.NewServer(memory.New())
	DeferCleanup(upstream.Close)
	s := &scene{ctx: context.Background(), front: must(awsfront.New(upstream.URL))}
	DeferCleanup(s.front.Close)
	s.config = s.front.Config(account)
	s.config.Region = home
	role := "arn:aws:iam::" + account + ":role/vault"
	keyPolicy := string(must(json.Marshal(map[string]any{"Statement": []any{map[string]any{"Effect": "Allow", "Principal": map[string]string{"AWS": role}, "Action": "kms:DeriveSharedSecret",
		"Condition": map[string]any{"StringEqualsIgnoreCase": map[string]string{"kms:RecipientAttestation:NitroTPMPCR4": release["4"], "kms:RecipientAttestation:NitroTPMPCR12": release["12"]}}}}})))
	keys := kms.NewFromConfig(s.config)
	key := *must(keys.CreateKey(s.ctx, &kms.CreateKeyInput{KeyUsage: kmstypes.KeyUsageTypeKeyAgreement, KeySpec: kmstypes.KeySpecEccNistP256, Policy: &keyPolicy})).KeyMetadata.Arn
	trail := *must(cloudtrail.NewFromConfig(s.config).CreateTrail(s.ctx, &cloudtrail.CreateTrailInput{Name: aws.String("vault"), S3BucketName: aws.String(bucket), IsMultiRegionTrail: aws.Bool(true), EnableLogFileValidation: aws.Bool(true)})).TrailARN
	s.member = &vault.Enrolled{Digest: "as enrolled", Since: enrolled, Member: vault.Member{Organization: "acme", Name: "vault", Role: vault.RoleVault, ShareKey: must(attest.ReadKMSKey(s.ctx, keys, key)).Bytes(),
		AWS: &vault.AWS{Account: account, Region: home, Role: role, Key: key, Trail: trail, Bucket: bucket, Canaries: []string{canary}, Probe: strings.Replace(canary, "backup-root-key", "probe", 1)}}}
	s.trust = &policy.Trust{Name: "hardened", MaxAge: "10m", Checks: []string{policy.CheckIdentity, policy.CheckKeyPolicy, policy.CheckLogs, policy.CheckCanaries}, Measurements: []policy.Measurement{{Release: "v1", PCRs: release}}}
	s.state = &vault.State{Requests: map[string]*vault.Record[vault.Request]{}, Tripped: map[string]bool{}}
	s.start(GinkgoT().TempDir())
	return s
}

// start runs a new observer, with what the one before it left behind.
func (s *scene) start(directory string) {
	s.observer = &Observer{Node: &vault.Node{Now: time.Now}, ProbeWait: 3 * time.Second, Delivery: Delivery, Directory: directory}
}

// look makes the checks, and gives those that failed.
func (s *scene) look() map[string]string {
	GinkgoHelper()
	s.target = &target{state: s.state, member: s.member, trust: s.trust, config: s.config}
	Expect(s.observer.begin(s.target)).To(Succeed())
	failed := s.observer.look(s.ctx, s.target)
	for name, problem := range failed {
		if problem == "" {
			delete(failed, name)
		}
	}
	Expect(s.target.history.save()).To(Succeed())
	return failed
}

func (s *scene) trail(region string) awsfront.Trail {
	return awsfront.Trail{Account: account, Name: "vault", Bucket: bucket, Region: region, Home: home}
}

// digest ends an hour in both regions, and gives the digest of the vault's.
func (s *scene) digest(end time.Time) string {
	GinkgoHelper()
	must(s.front.Digest(s.ctx, s.trail("us-east-1"), end))
	return must(s.front.Digest(s.ctx, s.trail(home), end))
}

// files are the log files of the vault's region, by their names.
func (s *scene) files() (names []string) {
	GinkgoHelper()
	for _, object := range must(s.front.S3(account).ListObjectsV2(s.ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String("AWSLogs/" + account + "/CloudTrail/" + home + "/")})).Contents {
		names = append(names, *object.Key)
	}
	return names
}

func (s *scene) reads(secret string, at time.Time) string {
	return s.front.Happens(account, awsfront.Happening{Region: home, Source: "secretsmanager.amazonaws.com", Name: "GetSecretValue", At: at, Who: "mallory", Parameters: map[string]any{"secretId": secret}})
}

func (s *scene) changes(source, name string, at time.Time, parameters map[string]any) {
	s.front.Happens(account, awsfront.Happening{Region: home, Source: source + ".amazonaws.com", Name: name, At: at, Who: "mallory", Parameters: parameters})
}

func failing(check, reason string) OmegaMatcher {
	return And(HaveLen(1), HaveKeyWithValue(check, ContainSubstring(reason)))
}

var _ = Describe("an observer", func() {
	var (
		s        *scene
		now      time.Time
		enrolled time.Time
	)
	// CloudTrail has forgotten what happened then, so only log files have it.
	old := func(days int) time.Time { return enrolled.Add(time.Duration(days) * day) }
	BeforeEach(func() {
		now = time.Now().UTC().Truncate(time.Second)
		enrolled = now.Add(-110 * day)
		s = newScene(enrolled)
		s.digest(enrolled.Add(-time.Hour))
	})

	It("vouches for the log only until its allowance before the last digest", func() {
		s.digest(old(1))
		s.digest(now.Add(-time.Hour))
		Expect(s.look()).To(BeEmpty())
		Expect(s.target.covers).To(Equal(now.Add(-time.Hour - Delivery)))

		s.trust.Checks = []string{policy.CheckIdentity, policy.CheckKeyPolicy, policy.CheckCanaries}
		Expect(s.look()).To(BeEmpty())
		Expect(s.target.covers).To(BeZero())
	})

	It("reads the grants on every page", func() {
		s.digest(now)
		keys := kms.NewFromConfig(s.config)
		grant := func(operation kmstypes.GrantOperation) {
			must(keys.CreateGrant(s.ctx, &kms.CreateGrantInput{KeyId: &s.member.AWS.Key, GranteePrincipal: aws.String("mallory"), Operations: []kmstypes.GrantOperation{operation}}))
		}
		for range 50 {
			grant(kmstypes.GrantOperationDescribeKey)
		}
		grant(kmstypes.GrantOperationDeriveSharedSecret)
		// The emulator does not log CreateGrant, which would fail the check by itself.
		Expect(s.look()).To(failing(policy.CheckKeyPolicy, "allows key agreement without attestation"))
	})

	It("checks that the key is the enrolled one, and stays in its region", func() {
		s.digest(now)
		enrolledKey := s.member.ShareKey
		s.member.ShareKey = append([]byte{}, enrolledKey...)
		s.member.ShareKey[10] ^= 1
		Expect(s.look()).To(failing(policy.CheckKeyPolicy, "is not the one that the vault was enrolled with"))

		s.member.ShareKey = enrolledKey
		s.member.AWS.Key = *must(kms.NewFromConfig(s.config).CreateKey(s.ctx, &kms.CreateKeyInput{KeyUsage: kmstypes.KeyUsageTypeKeyAgreement, MultiRegion: aws.Bool(true)})).KeyMetadata.Arn
		Expect(s.look()).To(failing(policy.CheckKeyPolicy, "can be copied to other regions"))
	})

	It("fails while a log file is missing or altered, and forgets neither when it starts again", func() {
		s.reads(canary, old(2))
		s.digest(old(3))
		s.digest(now)
		file := s.files()[0]
		back := must(s.front.Withhold(s.ctx, s.trail(home), file))
		missing := func() {
			GinkgoHelper()
			Expect(s.look()).To(failing(policy.CheckLogs, "NoSuchKey"))
			Expect(s.target.covers).To(BeZero())
		}
		missing()
		s.start(s.observer.Directory)
		missing()
		Expect(back()).To(Succeed())

		store := s.front.S3(account)
		read := func(name string) []byte {
			object := must(store.GetObject(s.ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: &name}))
			defer func() { Expect(object.Body.Close()).To(Succeed()) }()
			return must(io.ReadAll(object.Body))
		}
		put := func(data []byte) {
			must(store.PutObject(s.ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: &file, Body: bytes.NewReader(data)}))
		}
		original := read(file)
		// Another file of the same log is as well made, and not what was signed.
		s.changes("ec2", "StopInstances", old(4), nil)
		s.digest(now.Add(time.Second))
		put(read(s.files()[1]))
		Expect(s.look()).To(failing(policy.CheckLogs, "it is not as it was when CloudTrail wrote it"))
		Expect(s.target.covers).To(BeZero())
		put(original)
		Expect(s.look()).To(failing(policy.CheckCanaries, "mallory used canary "+canary))
		Expect(s.target.covers).NotTo(BeZero())
	})

	It("follows the chain of digests all the way, however long it is", func() {
		var first string
		for hours := 60; hours >= 0; hours-- {
			object := s.digest(now.Add(-time.Duration(hours) * time.Hour))
			if hours == 58 {
				first = object
			}
		}
		back := must(s.front.Withhold(s.ctx, s.trail(home), first))
		Expect(s.look()).To(failing(policy.CheckLogs, "NoSuchKey"))
		Expect(back()).To(Succeed())
		Expect(s.look()).To(BeEmpty())

		By("the last one that it verified being gone")
		must(s.front.Withhold(s.ctx, s.trail(home), s.target.history.Digests[home].Object))
		Expect(s.look()).To(failing(policy.CheckLogs, "NoSuchKey"))
	})

	It("waits for a digest that comes after a later one", func() {
		early := s.digest(now.Add(-time.Hour))
		back := must(s.front.Withhold(s.ctx, s.trail(home), early))
		s.digest(now)
		Expect(s.look()).To(failing(policy.CheckLogs, "NoSuchKey"))
		Expect(back()).To(Succeed())
		Expect(s.look()).To(BeEmpty())
	})

	It("finds what comes to the log files late, and what CloudTrail has forgotten", func() {
		s.front.Delay(2 * day)
		s.reads(canary, old(1))
		s.digest(old(2))
		Expect(s.files()).To(BeEmpty())
		s.digest(now)
		Expect(s.files()).To(HaveLen(1))
		s.front.Delay(0)
		Expect(s.look()).To(failing(policy.CheckCanaries, "mallory used canary "+canary))
		Expect(s.target.trips).To(HaveLen(1))
		// A trip that was stated is not stated again, and holders look at it themselves.
		s.state.Tripped["acme/vault "+s.target.trips[0].Event] = true
		Expect(s.look()).To(BeEmpty())
	})

	It("still fails for a change that was taken back, until the vault is enrolled again", func() {
		s.changes("kms", "PutKeyPolicy", old(1), map[string]any{"keyId": s.member.AWS.Key})
		s.digest(old(2))
		s.digest(now)
		changed := failing(policy.CheckKeyPolicy, "mallory changed it with PutKeyPolicy")
		Expect(s.look()).To(changed)
		s.start(s.observer.Directory)
		// It is in what the observer keeps, not only in the log.
		must(s.front.Withhold(s.ctx, s.trail(home), s.files()[0]))
		Expect(s.look()).To(changed)
		kept := must(filepath.Glob(filepath.Join(s.observer.Directory, "*")))
		Expect(kept).To(HaveLen(1))
		Expect(must(os.Stat(kept[0])).Mode().Perm()).To(Equal(os.FileMode(0o600)))

		s.member.Since = old(3)
		Expect(s.look()).To(BeEmpty())
		Expect(must(filepath.Glob(filepath.Join(s.observer.Directory, "*")))).To(HaveLen(2))
	})

	It("looks things up only after its probe shows", func() {
		s.digest(now)
		s.front.Delay(time.Second)
		time.AfterFunc(300*time.Millisecond, func() {
			s.changes("cloudtrail", "StopLogging", now.Add(-time.Minute), map[string]any{"name": s.member.AWS.Trail})
			s.changes("kms", "CreateGrant", now.Add(-time.Minute), map[string]any{"keyId": s.member.AWS.Key})
		})
		Expect(s.look()).To(And(HaveLen(2), HaveKeyWithValue(policy.CheckLogs, ContainSubstring("StopLogging")), HaveKeyWithValue(policy.CheckKeyPolicy, ContainSubstring("CreateGrant"))))
	})

	It("needs its probe only to say that the log is fresh", func() {
		s.digest(now)
		s.front.Silence(true)
		Expect(s.look()).To(failing(policy.CheckCanaries, "does not show the probe"))
		Expect(s.target.covers).To(Equal(now.Add(-Delivery)))
	})

	DescribeTable("finds changes to the vault's role where AWS logs them", func(days int) {
		s.changes("iam", "AttachRolePolicy", old(days), map[string]any{"roleName": "vault"})
		s.changes("iam", "AttachRolePolicy", old(days), map[string]any{"roleName": "vault-of-somebody-else"})
		s.digest(now)
		Expect(s.look()).To(failing(policy.CheckKeyPolicy, "AttachRolePolicy"))
		Expect(s.target.history.Events).To(HaveLen(1))
	}, Entry("in the log files", 1), Entry("in CloudTrail", 109))

	DescribeTable("knows a canary by each of its names, and by no other", func(asked string, trips bool) {
		s.digest(now.Add(-time.Minute))
		s.reads(asked, now.Add(-time.Second))
		if trips {
			Expect(s.look()).To(failing(policy.CheckCanaries, "used canary"))
			return
		}
		Expect(s.look()).To(BeEmpty())
	},
		Entry("its ARN", canary, true),
		Entry("its ARN without what AWS added", strings.TrimSuffix(canary, "-AbCdEf"), true),
		Entry("its name", "backup-root-key", true),
		Entry("a longer name", "my-backup-root-key", false),
		Entry("the ARN of a longer name", strings.Replace(canary, "root-key", "root-key-2", 1), false),
	)

	It("checks each use of the key in the log files, once it knows the requests of then", func() {
		uses := func(at time.Time, measured string) {
			s.changes("kms", "DeriveSharedSecret", at, map[string]any{"keyId": s.member.AWS.Key, "note": measured})
		}
		uses(old(1), "")
		s.digest(now)
		Expect(s.look()).To(failing(policy.CheckKeyPolicy, "by something that is no accepted release"))
		s.member.Since = old(2)
		s.state.Fresh = map[string]time.Time{"acme": now.Add(-time.Minute)}
		uses(now.Add(-time.Second), "")
		Expect(s.look()).To(BeEmpty())
		s.state.Fresh = nil
		Expect(s.look()).To(failing(policy.CheckKeyPolicy, "by something that is no accepted release"))
	})

	It("does not run without what its word depends on", func() {
		s.observer.Delivery = 0
		Expect(s.observer.begin(&target{state: s.state, member: s.member})).To(MatchError(ContainSubstring("an allowance for the delivery")))
		s.start(s.observer.Directory)
		h := must(openHistory(s.observer.Directory, s.member))
		Expect(os.WriteFile(h.path, []byte("{"), 0o600)).To(Succeed())
		Expect(s.observer.begin(&target{state: s.state, member: s.member})).To(MatchError(ContainSubstring(fmt.Sprintf("%s: ", h.path))))
	})
})
