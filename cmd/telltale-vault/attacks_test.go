package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/holder"
	"github.com/flanksource/telltale/pkg/vault/operation/sign"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

const patience = 45 * time.Second

var tokenWish = client.Wish{Secret: "github-app-key", Operation: "github-token", Input: map[string]any{"repository": "deploy"}, Reason: "deploy v1.4.0"}

func (w *world) ask(ctx context.Context, who string, wish client.Wish) *client.Asked {
	GinkgoHelper()
	return must(client.Ask(ctx, w.people[who].node, wish))
}

func (w *world) approve(ctx context.Context, who, id string) error {
	p := w.people[who]
	return client.Approve(ctx, p.node, http.DefaultClient, p.share, id)
}

func (w *world) result(ctx context.Context, who string, asked *client.Asked) (string, error) {
	text, err := client.Result(ctx, w.people[who].node, asked)
	return string(text), err
}

// allow has people approve until it works, and gives the result.
func (w *world) allow(ctx context.Context, asker string, asked *client.Asked, who ...string) string {
	GinkgoHelper()
	for _, name := range who {
		Eventually(func() error { return w.approve(ctx, name, asked.ID) }, patience, "500ms").Should(Succeed(), name)
	}
	var text string
	Eventually(func() (err error) { text, err = w.result(ctx, asker, asked); return err }, patience, "500ms").Should(Succeed())
	return text
}

// checks are the latest that each observer made of a vault.
func (w *world) checks(ctx context.Context, name string) (map[string]map[string]string, error) {
	state, err := w.people["acme/admin-1"].node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	latest := map[string]map[string]string{}
	for _, o := range state.Observations {
		if o.Body.Vault == name {
			latest[o.By] = o.Body.Checks
		}
	}
	return latest, nil
}

// failing are the checks that every observer now sees fail, with one reason.
func (w *world) failing(ctx context.Context, name string) func() (map[string]string, error) {
	return func() (map[string]string, error) {
		latest, err := w.checks(ctx, name)
		if err != nil || len(latest) < 2 {
			return nil, errors.Join(err, fmt.Errorf("%d observers", len(latest)))
		}
		var common map[string]string
		for _, checks := range latest {
			failed := map[string]string{}
			for check, problem := range checks {
				if problem != "" {
					failed[check] = problem
				}
			}
			if common != nil && !slices.Equal(keysOf(common), keysOf(failed)) {
				return nil, errors.New("the observers do not agree yet")
			}
			common = failed
		}
		return common, nil
	}
}

func keysOf(m map[string]string) (keys []string) {
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// only expects one check to fail, for a reason.
func only(check, reason string) types.GomegaMatcher {
	return And(HaveLen(1), HaveKeyWithValue(check, ContainSubstring(reason)))
}

// broken changes a setting of acme-aws-1, sees that exactly one check fails, and
// repairs it. Where the log shows the change itself, the vault is enrolled again.
func (w *world) broken(ctx context.Context, check, reason string, breaks, repairs func(*cloud)) {
	GinkgoHelper()
	const name = "acme/acme-aws-1"
	Eventually(w.failing(ctx, name), patience, "500ms").Should(BeEmpty())
	breaks(w.clouds[name])
	Eventually(w.failing(ctx, name), patience, "500ms").Should(only(check, reason))
	repairs(w.clouds[name])
}

func attackSpecs(ctx context.Context, world func() *world) {
	Describe("an observer", func() {
		It("sees every setting that is broken, and nothing else", func() {
			w := world()
			trails := func(c *cloud) *cloudtrail.Client {
				return cloudtrail.NewFromConfig(w.front.Config(c.Account))
			}
			nothing := func(*cloud) {}
			By("AWS refusing to say something")
			w.broken(ctx, policy.CheckLogs, "AccessDenied", func(*cloud) { w.front.Deny("cloudtrail:GetTrailStatus", true) }, func(*cloud) { w.front.Deny("cloudtrail:GetTrailStatus", false) })
			By("logs that arrive no more, though all settings say so")
			w.broken(ctx, policy.CheckCanaries, "does not show the probe", func(*cloud) { w.front.Silence(true) }, func(*cloud) { w.front.Silence(false) })
			By("another release")
			w.broken(ctx, policy.CheckMeasurements, "does not run a release", func(c *cloud) {
				w.front.Reboot(c.instance, map[string]string{"4": strings.Repeat("ee", 48), "12": release["12"]})
			}, func(c *cloud) { w.front.Reboot(c.instance, release) })
			By("a digest of the log that is missing")
			var back func()
			w.broken(ctx, policy.CheckLogs, "NoSuchKey", func(c *cloud) { back = w.hideDigest(ctx, c) }, func(*cloud) { back() })
			By("a bucket whose locks an administrator can bypass")
			w.broken(ctx, policy.CheckWORM, "GOVERNANCE mode", func(c *cloud) { w.lock(ctx, c, s3types.ObjectLockRetentionModeGovernance) }, nothing)
			w.lock(ctx, w.clouds["acme/acme-aws-1"], s3types.ObjectLockRetentionModeCompliance)
			Eventually(w.failing(ctx, "acme/acme-aws-1"), patience, "500ms").Should(only(policy.CheckWORM, "PutBucketObjectLockConfiguration"))
			w.again(ctx, "acme/acme-aws-1")
			By("a trail that was stopped, also after it runs again")
			w.broken(ctx, policy.CheckLogs, "the trail is stopped", func(c *cloud) { must(trails(c).StopLogging(ctx, &cloudtrail.StopLoggingInput{Name: &c.Trail})) }, func(c *cloud) {
				must(trails(c).StartLogging(ctx, &cloudtrail.StartLoggingInput{Name: &c.Trail}))
			})
			Eventually(w.failing(ctx, "acme/acme-aws-1"), patience, "500ms").Should(only(policy.CheckLogs, "StopLogging"))
			w.again(ctx, "acme/acme-aws-1")
			By("a trail that leaves out KMS")
			w.broken(ctx, policy.CheckLogs, "leaves out the events of kms.amazonaws.com", func(c *cloud) { w.selectEvents(ctx, c, "kms.amazonaws.com") }, func(c *cloud) { w.selectEvents(ctx, c) })
			w.again(ctx, "acme/acme-aws-1")
			By("a key policy without measurements")
			w.broken(ctx, policy.CheckKeyPolicy, "without the measurements", func(c *cloud) { w.putKeyPolicy(ctx, c, false) }, func(c *cloud) { w.putKeyPolicy(ctx, c, true) })
			Eventually(w.failing(ctx, "acme/acme-aws-1"), patience, "500ms").Should(only(policy.CheckKeyPolicy, "PutKeyPolicy"))
			w.again(ctx, "acme/acme-aws-1")
			Eventually(w.failing(ctx, "acme/acme-aws-1"), patience, "500ms").Should(BeEmpty())
		})
	})

	Describe("a request", func() {
		It("is refused without the partner, whatever Acme does", func() {
			w := world()
			asked := w.ask(ctx, "acme/deploy-job", tokenWish)
			for _, name := range []string{"acme/alice-iphone", "acme/bob-iphone"} {
				Eventually(func() error { return w.approve(ctx, name, asked.ID) }, patience, "500ms").Should(Succeed())
			}
			Consistently(func() error { _, err := w.result(ctx, "acme/deploy-job", asked); return err }, "4s", "500ms").Should(MatchError(client.ErrNoResult))
		})

		It("is refused for what the policy does not allow, by who may not ask, and by who asked", func() {
			w := world()
			payroll := tokenWish
			payroll.Input = map[string]any{"repository": "payroll"}
			asked := w.ask(ctx, "acme/deploy-job", payroll)
			Expect(w.approve(ctx, "acme/alice-iphone", asked.ID)).To(MatchError(ContainSubstring("no rule of operation github-token permits it")))
			Eventually(func() error { _, err := w.result(ctx, "acme/deploy-job", asked); return err }, patience, "500ms").Should(MatchError(ContainSubstring("refused by acme/acme-aws-1")))

			reshare := w.ask(ctx, "acme/deploy-job", client.Wish{Secret: "github-app-key", Operation: "reshare", Reason: "mine"})
			Expect(w.approve(ctx, "acme/alice-iphone", reshare.ID)).To(MatchError(ContainSubstring("only an administrator can ask to reshare")))

			own := w.ask(ctx, "acme/alice-mac", tokenWish)
			Eventually(func() error { return w.approve(ctx, "acme/alice-mac", own.ID) }, patience, "500ms").Should(MatchError(ContainSubstring("nobody approves their own request")))
		})

		It("waits until it settled, when it is a dangerous one", func() {
			w := world()
			digest := strings.Repeat("ab", 32)
			asked := w.ask(ctx, "acme/deploy-job", client.Wish{Secret: "release-key", Operation: "sign-release", Input: map[string]any{"sha256": digest}, Reason: "release v1.4.0"})
			Expect(w.approve(ctx, "acme/alice-iphone", asked.ID)).To(And(MatchError(holder.ErrWait), MatchError(ContainSubstring("the request settles at"))))
			var signed sign.Signature
			Expect(json.Unmarshal([]byte(w.allow(ctx, "acme/deploy-job", asked, "acme/alice-iphone", "partner/carol-iphone")), &signed)).To(Succeed())
			Expect(signed.Signature).NotTo(BeEmpty())
		})

		It("has a list of digests signed with one approval of each group", func() {
			w := world()
			names, list := []string{"app (arm64)", "app (x86_64)", "telltale (arm64)", "telltale (x86_64)", "enclave (arm64)", "enclave (x86_64)"}, ""
			for i, name := range names {
				list += fmt.Sprintf("%s  %s\n", strings.Repeat(fmt.Sprintf("%02x", i+1), 32), name)
			}
			wish := client.Wish{Secret: "release-key", Operation: "sign-files", Input: map[string]any{"digests": list}, Reason: "release v1.4.0"}
			asked := w.ask(ctx, "acme/deploy-job", wish)
			var signed sign.Signatures
			Expect(json.Unmarshal([]byte(w.allow(ctx, "acme/deploy-job", asked, "acme/alice-iphone", "partner/carol-iphone")), &signed)).To(Succeed())
			Expect(signed.Signatures).To(HaveLen(len(names)))
			for i, name := range names {
				Expect(signed.Signatures[i]).To(And(HaveField("Name", name), HaveField("Signature", Not(BeEmpty()))))
			}

			wish.Input = map[string]any{"digests": list + "abcd  one more"}
			Expect(w.approve(ctx, "acme/alice-iphone", w.ask(ctx, "acme/deploy-job", wish).ID)).To(MatchError(ContainSubstring("digests: line 7")))
		})

		It("cannot be changed, and its approval cannot be used for another", func() {
			w := world()
			first, second := w.ask(ctx, "acme/deploy-job", tokenWish), w.ask(ctx, "acme/deploy-job", tokenWish)
			alice := w.people["acme/alice-iphone"]
			var c, other *holder.Case
			Eventually(func() (err error) {
				if c, err = client.Find(ctx, alice.node, first.ID); err == nil {
					other, err = client.Find(ctx, alice.node, second.ID)
				}
				if err == nil && (len(c.Offers()) == 0 || len(other.Offers()) == 0) {
					err = holder.ErrWait
				}
				return err
			}, patience, "500ms").Should(Succeed())
			var share *holder.Share
			Eventually(func() (err error) {
				share, err = c.Give(ctx, alice.node, alice.share, c.Offers()[0])
				return err
			}, patience, "1s").Should(Succeed())
			share.Offer = other.Offers()[0]
			Expect(other.Send(ctx, http.DefaultClient, share)).To(MatchError(ContainSubstring("no ledger says that alice-iphone gave this share")))
			Eventually(func() error { return w.approve(ctx, "partner/carol-iphone", second.ID) }, patience, "500ms").Should(Succeed())
			Consistently(func() error { _, err := w.result(ctx, "acme/deploy-job", second); return err }, "4s", "500ms").Should(MatchError(client.ErrNoResult))
			_, err := c.Envelope.Body.Release("alice-iphone", alice.share, other.State.Offers[share.Offer].Body.Key, []byte(share.Offer))
			Expect(err).NotTo(HaveOccurred())

			forged := *must(vault.NewSigned(vault.KindRequest, alice.node.Origin(), time.Now(), nil, c.Request.Body))
			Expect(forged.Sign(w.people["acme/deploy-job"].node.Signer)).To(Succeed())
			forged.Payload = []byte(strings.Replace(string(forged.Payload), "deploy v1.4.0", "deploy v1.4.1", 1))
			Expect(alice.node.Record(ctx, &forged)).To(MatchError(ContainSubstring("the signature of acme/deploy-job is wrong")))
		})

		It("is refused by KMS and by holders, each on its own, when the executor runs something else", func() {
			w := world()
			c := w.clouds["acme/acme-aws-1"]
			Eventually(w.failing(ctx, c.name), patience, "500ms").Should(BeEmpty())
			w.front.Reboot(c.instance, map[string]string{"4": strings.Repeat("ee", 48), "12": release["12"]})
			asked := w.ask(ctx, "acme/deploy-job", tokenWish)
			Eventually(func() error { return w.approve(ctx, "acme/alice-iphone", asked.ID) }, patience, "500ms").Should(MatchError(ContainSubstring("does not run a release that the policy accepts")))
			Eventually(w.processes[c.name].said, patience, "500ms").Should(ContainSubstring("does not run a release that the policy accepts"))
			public := must(ecdh.P256().NewPublicKey(w.people[c.name].member.ShareKey))
			key := &attest.KMSKey{Context: ctx, Client: kms.NewFromConfig(w.as(c.access)), ID: c.Key, Machine: device(w.front.URL + "/front/attest?machine=" + c.instance), Public: public}
			peer := must(ecdh.P256().GenerateKey(rand.Reader)).PublicKey()
			_, err := key.ECDH(peer)
			Expect(err).To(MatchError(ContainSubstring("AccessDeniedException")))
			w.front.Reboot(c.instance, release)
			Eventually(w.failing(ctx, c.name), patience, "500ms").Should(BeEmpty())
			Expect(key.ECDH(peer)).NotTo(BeEmpty())
		})
	})

	Describe("a ledger", func() {
		It("goes on without the witnesses of a policy, and has its requests wait for them", func() {
			w := world()
			address := "partner/partner-aws"
			w.stop(address)
			asked := w.ask(ctx, "acme/deploy-job", tokenWish)
			Expect(w.approve(ctx, "acme/alice-iphone", asked.ID)).To(MatchError(ContainSubstring("too few witnesses cosigned the ledger: telltale-vault/test/acme has 0 of 1")))
			w.restart(address)
			w.allow(ctx, "acme/deploy-job", asked, "acme/alice-iphone", "partner/carol-iphone")
		})

		It("takes nothing from who is not enrolled, or for another ledger", func() {
			w := world()
			mallory := w.people["acme/deploy-job"].node.Signer
			mallory.Name = "acme/mallory"
			job := w.people["acme/deploy-job"].node
			unknown := must(vault.NewSigned(vault.KindRefusal, job.Origin(), time.Now(), nil, vault.Refusal{}))
			Expect(unknown.Sign(mallory)).To(Succeed())
			Expect(job.Record(ctx, unknown)).To(MatchError(ContainSubstring("nobody knows acme/mallory")))
			production := must(vault.NewSigned(vault.KindRefusal, "telltale-vault/production/acme", time.Now(), nil, vault.Refusal{}))
			Expect(production.Sign(job.Signer)).To(Succeed())
			Expect(job.Record(ctx, production)).To(MatchError(ContainSubstring("the statement is for ledger telltale-vault/production/acme")))
			observer := must(vault.NewSigned(vault.KindMember, job.Origin(), time.Now(), nil, vault.Member{}))
			Expect(observer.Sign(job.Signer)).To(Succeed())
			Expect(job.Record(ctx, observer)).To(MatchError(ContainSubstring("is for administrators")))
		})
	})

	Describe("a canary", func() {
		It("blocks its vault until both organizations clear it", func() {
			w := world()
			const name = "acme/acme-aws-1"
			Eventually(w.failing(ctx, name), patience, "500ms").Should(BeEmpty())
			c := w.clouds[name]
			must(secretsmanager.NewFromConfig(w.front.Config(c.Account)).GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &c.Canaries[0]}))
			admin := w.people["acme/admin-1"].node
			trips := func() (ids []string, err error) {
				state, err := admin.Sync(ctx)
				if err != nil {
					return nil, err
				}
				for id := range state.Trips {
					ids = append(ids, id)
				}
				return ids, nil
			}
			Eventually(trips, patience, "500ms").ShouldNot(BeEmpty())
			asked := w.ask(ctx, "acme/deploy-job", tokenWish)
			Eventually(func() error { return w.approve(ctx, "acme/alice-iphone", asked.ID) }, patience, "500ms").Should(MatchError(ContainSubstring("a canary of acme/acme-aws-1 was used")))

			time.Sleep(4 * time.Second)
			ids := must(trips())
			alone := must(client.Clear(ctx, admin, ids[0], "a drill"))
			w.countersign(alone, "acme/admin-2")
			Expect(alone.Record(ctx, admin)).To(MatchError(ContainSubstring("0 of the 1 administrators that partner needs signed it")))
			Expect(trips()).To(HaveLen(len(ids)))
			for _, id := range ids {
				both := must(client.Clear(ctx, admin, id, "a drill"))
				w.countersign(both, "acme/admin-2", "partner/admin-1")
				Expect(both.Record(ctx, admin)).To(Succeed())
			}
			Consistently(trips, "7s", "1s").Should(BeEmpty())
			Eventually(w.failing(ctx, name), patience, "500ms").Should(BeEmpty())
			w.allow(ctx, "acme/deploy-job", asked, "acme/alice-iphone", "partner/dan-mac")
		})
	})

	Describe("a member who leaves", func() {
		It("cannot help any more, and its old share is of no use for what is split again", func() {
			w := world()
			admin := w.people["acme/admin-1"].node
			before := must(admin.Sync(ctx)).Envelopes["github-app-key"].Body
			Expect(client.Suspend(ctx, admin, "acme/bob-iphone", "lost")).To(Succeed())
			asked := w.ask(ctx, "acme/deploy-job", tokenWish)
			Eventually(func() error { return w.approve(ctx, "acme/bob-iphone", asked.ID) }, patience, "500ms").Should(MatchError(ContainSubstring("acme/bob-iphone is suspended: lost")))

			w.newPerson(ctx, "acme/erin-iphone", "erin", vault.RoleDevice)
			next := *w.document
			next.Spec.Revision++
			next.Spec.Groups = slices.Clone(next.Spec.Groups)
			next.Spec.Groups[0].Members = []string{"alice-iphone", "alice-mac", "erin-iphone"}
			w.document = &next
			w.apply(ctx, &next)
			_, err := client.Find(ctx, w.people["acme/alice-iphone"].node, w.ask(ctx, "acme/deploy-job", tokenWish).ID)
			Expect(err).To(MatchError(ContainSubstring("still split for an older policy: reshare it first")))

			reshare := w.ask(ctx, "acme/admin-1", client.Wish{Secret: "github-app-key", Operation: "reshare", Reason: "a phone was lost"})
			Expect(w.allow(ctx, "acme/admin-1", reshare, "acme/alice-iphone", "partner/carol-iphone")).To(MatchJSON(fmt.Sprintf(`{"version":%d}`, before.Version+1)))

			after := must(admin.Sync(ctx)).Envelopes["github-app-key"].Body
			bob, stranger := w.people["acme/bob-iphone"], must(ecdh.P256().GenerateKey(rand.Reader))
			_, err = after.Release("bob-iphone", bob.share, stranger.PublicKey().Bytes(), nil)
			Expect(err).To(MatchError(ContainSubstring("bob-iphone holds no share")))
			old := must(before.Release("bob-iphone", bob.share, stranger.PublicKey().Bytes(), nil))
			old.Holder = "erin-iphone"
			_, err = after.Open(stranger, nil, []envelope.Released{*old})
			Expect(err).To(MatchError(ContainSubstring("erin-iphone")))
			w.allow(ctx, "acme/deploy-job", w.ask(ctx, "acme/deploy-job", tokenWish), "acme/erin-iphone", "partner/carol-iphone")
		})
	})
}

func (w *world) putKeyPolicy(ctx context.Context, c *cloud, strict bool) {
	GinkgoHelper()
	must(kms.NewFromConfig(w.front.Config(c.Account)).PutKeyPolicy(ctx, &kms.PutKeyPolicyInput{KeyId: &c.Key, PolicyName: aws.String("default"), Policy: aws.String(c.keyPolicy(strict)), BypassPolicyLockoutSafetyCheck: true}))
}
