package broker_test

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	_ "modernc.org/sqlite"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/signin"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func TestBroker(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access broker")
}

const document = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: staging}
spec:
  principals: [{provider: google, claims: {groups: engineering}}]
  roles:
    - {name: read, kubernetes: {cluster: staging, clusterRole: view}, approval: auto, maxDuration: 1h, access: [local-proxy, install]}
    - {name: logs, kubernetes: {cluster: staging, clusterRole: logs}, approval: self, maxDuration: 1h, access: [local-proxy, install]}
    - {name: inventory, kubernetes: {cluster: staging, clusterRole: edit}, approval: self-2fa, maxDuration: 1h, access: [local-proxy]}
    - {name: admin, kubernetes: {cluster: staging, clusterRole: cluster-admin}, privileged: true, approval: two-man, approvers: [{claims: {groups: platform}}], maxDuration: 1h, access: [local-proxy]}
    - {name: glass, kubernetes: {cluster: staging, clusterRole: cluster-admin}, privileged: true, emergency: true, approval: self-2fa, approvers: [{claims: {groups: platform}}], maxDuration: 1h, access: [local-proxy]}
`

func person(name string, groups ...any) *identity.Caller {
	return &identity.Caller{Provider: "google", Subject: name, Client: "https://telltale.example.com/cli",
		Claims: jwt.MapClaims{"email": name + "@example.com", "groups": groups}}
}

// tap is the answer of a passkey that the tests accept.
var tap = []byte("tap")

var _ = Describe("a grant", func() {
	var (
		ctx      = context.Background()
		database *sql.DB
		options  broker.Options
		b        *broker.Broker
		now      time.Time
		policy   string
		others   []string // policies beside it
		admins   map[string]bool
		alerts   []string
	)
	ada, grace, alan := person("ada", "engineering"), person("grace", "platform"), person("alan", "engineering")

	BeforeEach(func() {
		var err error
		database, err = sql.Open("sqlite", "file:"+filepath.Join(GinkgoT().TempDir(), "db")+"?_pragma=busy_timeout(5000)")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(database.Close)
		_, err = database.Exec(broker.Schema + signin.Schema)
		Expect(err).NotTo(HaveOccurred())
		now, policy, others, admins, alerts = time.Unix(1_800_000_000, 0), document, nil, map[string]bool{}, nil
		options = broker.Options{
			Database: database, Now: func() time.Time { return now },
			Policies: func(context.Context) (policies []access.AccessPolicy, err error) {
				for _, document := range append([]string{policy}, others...) {
					decoded, err := access.Decode([]byte(document))
					if err != nil {
						return nil, err
					}
					if err := decoded.Validate(); err != nil {
						return nil, err
					}
					policies = append(policies, *decoded)
				}
				return policies, nil
			},
			Administers: func(_ context.Context, caller *identity.Caller) (bool, error) { return admins[caller.Subject], nil },
			Verify: func(_ context.Context, step broker.Step) error {
				if string(step.Answer) != string(tap) {
					return errors.New("not the passkey of " + step.Caller.Subject)
				}
				return nil
			},
			Alert: func(_ context.Context, grant broker.Grant) error { alerts = append(alerts, grant.Role); return nil },
			Transform: func(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
				return transform.Evaluate(expression, variables)
			},
		}
		b, err = broker.New(options)
		Expect(err).NotTo(HaveOccurred())
	})

	wish := func(role string) broker.Wish {
		return broker.Wish{Policy: "staging", Role: role, Reason: "OPS-1", Duration: 30 * time.Minute, Device: "laptop"}
	}
	request := func(role string) *broker.Grant {
		GinkgoHelper()
		grant, err := b.Request(ctx, ada, wish(role))
		Expect(err).NotTo(HaveOccurred())
		return grant
	}
	redeem := func(id string) (*broker.Lease, error) { return b.Redeem(ctx, ada, id, "laptop") }
	events := func(id string) (names []string) {
		GinkgoHelper()
		history, err := b.History(ctx, id)
		Expect(err).NotTo(HaveOccurred())
		for _, event := range history {
			names = append(names, event.Event+" "+event.Subject)
		}
		return names
	}
	refused := func(why string) OmegaMatcher {
		return And(MatchError(broker.ErrRefused), MatchError(ContainSubstring(why)))
	}

	It("starts at once where nobody has to agree, and ends on time", func() {
		grant := request("logs")
		Expect(*grant).To(MatchFields(IgnoreExtras, Fields{
			"State": Equal(broker.Approved), "Access": Equal(credential.LocalProxy), "Ends": Equal(now.Add(30 * time.Minute)), "Duration": Equal(30 * time.Minute),
		}))
		lease, err := redeem(grant.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(lease.Until).To(Equal(now.Add(broker.CredentialLifetime)), "a credential is shorter than its grant")
		Expect(lease.Role.Kubernetes).To(HaveField("Cluster", "staging"))
		now = now.Add(20 * time.Minute)
		lease, err = b.Renew(ctx, ada, grant.ID, "laptop")
		Expect(err).NotTo(HaveOccurred())
		Expect(lease.Until).To(Equal(grant.Ends), "and never outlives it")
		now = grant.Ends
		_, err = b.Renew(ctx, ada, grant.ID, "laptop")
		Expect(err).To(refused("over"))
		Expect(b.Expire(ctx)).To(Succeed())
		Expect(events(grant.ID)).To(Equal([]string{"requested ada", "redeemed ada", "renewed ada", "expired "}))
	})

	It("needs a reason, a device and a duration that the role allows", func() {
		for why, change := range map[string]func(*broker.Wish){
			"needs a reason":       func(w *broker.Wish) { w.Reason = " " },
			"needs a device":       func(w *broker.Wish) { w.Device = "" },
			"can last up to 1h":    func(w *broker.Wish) { w.Duration = 2 * time.Hour },
			"at least a minute":    func(w *broker.Wish) { w.Duration = time.Second },
			"cannot be had by":     func(w *broker.Wish) { w.Access = credential.RemoteProxy },
			"there is no policy":   func(w *broker.Wish) { w.Policy = "other" },
			`role "x" is not offe`: func(w *broker.Wish) { w.Role = "x" },
		} {
			wanted := wish("logs")
			change(&wanted)
			_, err := b.Request(ctx, ada, wanted)
			Expect(err).To(refused(why))
		}
		_, err := b.Request(ctx, grace, wish("logs"))
		Expect(err).To(refused("not offered"))
	})

	It("gives no role whose name another policy also has, since a credential says only the name", func() {
		held := request("logs")
		Expect(redeem(held.ID)).NotTo(BeNil())
		others = []string{strings.NewReplacer("name: staging", "name: weaker", "approval: self,", "approval: auto,").Replace(document)}
		others[0] = others[0][:strings.Index(others[0], "    - {name: inventory")]
		for _, policy := range []string{"staging", "weaker"} {
			wanted := wish("logs")
			wanted.Policy = policy
			_, err := b.Request(ctx, ada, wanted)
			Expect(err).To(refused(`more than one policy has a role "logs"`))
		}
		_, err := b.Renew(ctx, ada, held.ID, "laptop")
		Expect(err).To(refused("more than one policy"))
		request("inventory")
		Expect(b.Revoke(ctx, ada, held.ID)).To(Succeed())
	})

	It("waits for a second factor, which a missing or wrong one is not", func() {
		grant := request("inventory")
		Expect(grant.State).To(Equal(broker.Requested))
		_, err := redeem(grant.ID)
		Expect(err).To(refused("not approved"))
		_, err = b.Confirm(ctx, ada, grant.ID, []byte("wrong"))
		Expect(err).To(refused("second factor"))
		_, err = b.Confirm(ctx, alan, grant.ID, tap)
		Expect(err).To(refused("no such grant"))
		now = now.Add(5 * time.Minute)
		confirmed, err := b.Confirm(ctx, ada, grant.ID, tap)
		Expect(err).NotTo(HaveOccurred())
		Expect(confirmed.State).To(Equal(broker.Approved))
		Expect(confirmed.Ends).To(Equal(now.Add(30*time.Minute)), "the time starts once it can be used")
		Expect(redeem(grant.ID)).NotTo(BeNil())
	})

	It("cannot be confirmed or approved where nothing checks second factors", func() {
		options.Verify = nil
		b, _ = broker.New(options)
		grant := request("inventory")
		_, err := b.Confirm(ctx, ada, grant.ID, tap)
		Expect(err).To(refused("second factor"))
		admin := request("admin")
		_, err = b.Approve(ctx, grace, admin.ID, 0, tap)
		Expect(err).To(refused("second factor"))
	})

	DescribeTable("takes two people, in either order", func(approveFirst bool) {
		grant := request("admin")
		steps := []func() (*broker.Grant, error){
			func() (*broker.Grant, error) { return b.Confirm(ctx, ada, grant.ID, tap) },
			func() (*broker.Grant, error) { return b.Approve(ctx, grace, grant.ID, 10*time.Minute, tap) },
		}
		if approveFirst {
			steps[0], steps[1] = steps[1], steps[0]
		}
		first, err := steps[0]()
		Expect(err).NotTo(HaveOccurred())
		Expect(first.State).To(Equal(broker.Requested))
		_, err = redeem(grant.ID)
		Expect(err).To(refused("not approved"))
		second, err := steps[1]()
		Expect(err).NotTo(HaveOccurred())
		Expect(second.State).To(Equal(broker.Approved))
		Expect(second.Ends).To(Equal(now.Add(10*time.Minute)), "the approver can shorten it")
		Expect(redeem(grant.ID)).NotTo(BeNil())
	}, Entry("confirmed first", false), Entry("approved first", true))

	It("is approved by neither its requester nor a stranger, nor for longer", func() {
		both := person("ada", "engineering", "platform")
		grant, err := b.Request(ctx, both, wish("admin"))
		Expect(err).NotTo(HaveOccurred())
		_, err = b.Approve(ctx, both, grant.ID, 0, tap)
		Expect(err).To(refused("nobody can approve what they asked for"))
		_, err = b.Approve(ctx, alan, grant.ID, 0, tap)
		Expect(err).To(refused("not an approver"))
		_, err = b.Approve(ctx, grace, grant.ID, 45*time.Minute, tap)
		Expect(err).To(refused("longer than they asked"))
	})

	It("ends when an approver denies it", func() {
		grant := request("admin")
		Expect(b.Deny(ctx, alan, grant.ID)).To(refused("not an approver"))
		Expect(b.Deny(ctx, grace, grant.ID)).To(Succeed())
		_, err := b.Approve(ctx, grace, grant.ID, 0, tap)
		Expect(err).To(refused("denied"))
		Expect(events(grant.ID)).To(Equal([]string{"requested ada", "denied grace"}))
	})

	It("is no longer open after 30 minutes without approval", func() {
		grant := request("admin")
		now = now.Add(broker.RequestLifetime)
		_, err := b.Approve(ctx, grace, grant.ID, 0, tap)
		Expect(err).To(refused("over"))
	})

	It("belongs to one person on one device, and is redeemed once", func() {
		grant := request("logs")
		_, err := b.Redeem(ctx, alan, grant.ID, "laptop")
		Expect(err).To(refused("no such grant"))
		_, err = b.Redeem(ctx, ada, grant.ID, "another")
		Expect(err).To(refused("another device"))
		_, err = b.Renew(ctx, ada, grant.ID, "laptop")
		Expect(err).To(refused("not in use"))
		Expect(redeem(grant.ID)).NotTo(BeNil())
		_, err = redeem(grant.ID)
		Expect(err).To(refused("in use"))
	})

	It("follows the policy and the groups of the moment", func() {
		grant := request("logs")
		_, err := b.Redeem(ctx, person("ada"), grant.ID, "laptop")
		Expect(err).To(refused("not offered"), "who left the group")
		Expect(redeem(grant.ID)).NotTo(BeNil())
		policy = document + "  policy: |\n    @id(\"frozen\")\n    forbid (principal, action == Action::\"access:renew\", resource);\n"
		_, err = b.Renew(ctx, ada, grant.ID, "laptop")
		Expect(err).To(refused("staging/frozen"))
		policy = strings.Replace(document, "clusterRole: logs", "clusterRole: cluster-admin, namespaces: [a]", 1)
		policy = strings.Replace(policy, "approval: self, ", "privileged: true, approval: two-man, approvers: [{claims: {groups: platform}}], ", 1)
		_, err = b.Renew(ctx, ada, grant.ID, "laptop")
		Expect(err).To(refused("has changed"), "nobody agreed to what the role is now")
	})

	It("can be taken back by its holder, its approver or an administrator, and by nobody else", func() {
		for _, by := range []*identity.Caller{ada, grace, person("root")} {
			admins = map[string]bool{"root": true}
			grant := request("admin")
			_, err := b.Confirm(ctx, ada, grant.ID, tap)
			Expect(err).NotTo(HaveOccurred())
			_, err = b.Approve(ctx, grace, grant.ID, 0, tap)
			Expect(err).NotTo(HaveOccurred())
			Expect(redeem(grant.ID)).NotTo(BeNil())
			Expect(b.Revoke(ctx, alan, grant.ID)).To(refused("no such grant"))
			policy = strings.Replace(document, "name: admin,", "name: gone,", 1)
			Expect(b.Revoke(ctx, by, grant.ID)).To(Succeed(), "even once the role is gone")
			policy = document
			_, err = b.Renew(ctx, ada, grant.ID, "laptop")
			Expect(err).To(refused("revoked"))
			Expect(b.Revoke(ctx, by, grant.ID)).To(refused("revoked"))
		}
	})

	It("ends with all others of a lost device or a person who left", func() {
		first, second := request("logs"), request("read")
		other, err := b.Request(ctx, alan, wish("logs"))
		Expect(err).NotTo(HaveOccurred())
		elsewhere := wish("logs")
		elsewhere.Device = "desktop"
		third, err := b.Request(ctx, ada, elsewhere)
		Expect(err).NotTo(HaveOccurred())

		signIn := func(id, subject, device string) {
			GinkgoHelper()
			_, err := database.Exec(`INSERT INTO grants VALUES (?, 'google', ?, ?, 'cli', 'access', 1, 1, 9999999999)`, id, subject, `{"email":"`+subject+`@example.com"}`)
			Expect(err).NotTo(HaveOccurred())
			_, err = database.Exec(`INSERT INTO device_keys VALUES (?, ?, 9999999999)`, id, device)
			Expect(err).NotTo(HaveOccurred())
		}
		signIn("1", "ada", "laptop")
		signIn("2", "ada", "desktop")
		signIn("3", "alan", "laptop")
		signedIn := func() (ids string) {
			GinkgoHelper()
			Expect(database.QueryRow(`SELECT coalesce(group_concat(id), '') FROM grants`).Scan(&ids)).To(Succeed())
			return ids
		}

		laptop := broker.Whose{Person: "Ada@example.com", Device: "laptop"}
		Expect(b.RevokeAll(ctx, ada, laptop)).Error().To(refused("administrator"), "not even their own")
		Expect(b.Everybodys(ctx, alan, broker.Whose{})).Error().To(refused("administrator"))
		admins["grace"] = true
		Expect(b.RevokeAll(ctx, grace, broker.Whose{})).Error().To(refused("whose"))
		Expect(signedIn()).To(Equal("1,2,3"))
		Expect(b.Everybodys(ctx, grace, broker.Whose{})).To(HaveLen(4))
		Expect(b.Everybodys(ctx, grace, broker.Whose{Device: "desktop"})).To(ConsistOf(HaveField("ID", third.ID)))

		done, err := b.RevokeAll(ctx, grace, laptop)
		Expect(err).NotTo(HaveOccurred())
		Expect(*done).To(MatchAllFields(Fields{"SignIns": BeEquivalentTo(1), "Grants": ConsistOf(
			And(HaveField("ID", first.ID), HaveField("State", broker.Revoked)), HaveField("ID", second.ID))}))
		Expect(signedIn()).To(Equal("2,3"))
		Expect(b.Everybodys(ctx, grace, broker.Whose{Person: "ada"})).To(ConsistOf(HaveField("ID", third.ID)), "the other device keeps its own")
		Expect(b.RevokeAll(ctx, grace, broker.Whose{Person: "ada"})).To(HaveField("SignIns", BeEquivalentTo(1)))
		for _, grant := range []*broker.Grant{first, second, third} {
			Expect(events(grant.ID)).To(ContainElement("revoked grace"))
		}
		var recorded string
		Expect(database.QueryRow(`SELECT group_concat(subject || ' ended ' || person || ' ' || device, ';') FROM access_revocations`).Scan(&recorded)).To(Succeed())
		Expect(recorded).To(Equal("grace ended Ada@example.com laptop;grace ended ada "))
		held, err := b.Held(ctx, alan)
		Expect(err).NotTo(HaveOccurred())
		Expect(held).To(ConsistOf(HaveField("ID", other.ID)))
	})

	It("ends the grants even where the sign-ins cannot, and nothing without a record", func() {
		request("logs")
		admins["grace"] = true
		_, err := database.Exec(`ALTER TABLE grants RENAME TO gone`)
		Expect(err).NotTo(HaveOccurred())
		Expect(b.RevokeAll(ctx, grace, broker.Whose{Person: "ada"})).Error().To(MatchError(ContainSubstring("end the sign-ins")))
		Expect(b.Held(ctx, ada)).To(BeEmpty())

		grant := request("logs")
		_, err = database.Exec(`CREATE TRIGGER full BEFORE INSERT ON access_revocations BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
		Expect(err).NotTo(HaveOccurred())
		Expect(b.RevokeAll(ctx, grace, broker.Whose{Person: "ada"})).Error().To(MatchError(ContainSubstring("disk full")))
		Expect(b.Held(ctx, ada)).To(ConsistOf(HaveField("ID", grant.ID)))
	})

	It("tells the approvers of an emergency before it starts, or does not start", func() {
		grant := request("glass")
		Expect(alerts).To(BeEmpty())
		_, err := b.Confirm(ctx, ada, grant.ID, tap)
		Expect(err).NotTo(HaveOccurred())
		Expect(alerts).To(Equal([]string{"glass"}))

		options.Alert = func(context.Context, broker.Grant) error { return errors.New("no network") }
		b, _ = broker.New(options)
		grant = request("glass")
		_, err = b.Confirm(ctx, ada, grant.ID, tap)
		Expect(err).To(MatchError(ContainSubstring("no network")))
		_, err = redeem(grant.ID)
		Expect(err).To(refused("not approved"))

		options.Alert = nil
		b, _ = broker.New(options)
		_, err = b.Request(ctx, ada, wish("glass"))
		Expect(err).To(refused("nothing here tells"))
	})

	It("does not let an administrator of the policies approve a privileged role alone", func() {
		policy = strings.Replace(document, "approval: two-man, approvers: [{claims: {groups: platform}}]", "approval: self-2fa", 1)
		admins["ada"] = true
		_, err := b.Request(ctx, ada, wish("admin"))
		Expect(err).To(refused("two-man"))
	})

	DescribeTable("is changed by CEL before anything is decided, and only made smaller", func(expression string, minutes int, why string) {
		policy = document + "  transform: {grant: '" + expression + "'}\n"
		wanted := wish("logs")
		wanted.Access = credential.Install
		grant, err := b.Request(ctx, ada, wanted)
		if why != "" {
			Expect(err).To(refused(why))
			return
		}
		Expect(err).NotTo(HaveOccurred())
		Expect(grant.Duration).To(Equal(time.Duration(minutes) * time.Minute))
	},
		Entry("left alone", `grant`, 30, ""),
		Entry("capped, as in the guide", `grant.minutes > 20 ? grant.merge({"minutes": 20}) : grant`, 20, ""),
		Entry("shorter", `grant.merge({"minutes": 5})`, 5, ""),
		Entry("by who asks", `caller.subject == "ada" ? grant.merge({"minutes": 7}) : grant`, 7, ""),
		Entry("through a proxy instead", `grant.merge({"access": "local-proxy"})`, 30, ""),
		Entry("longer", `grant.merge({"minutes": 31})`, 0, "longer"),
		Entry("for nothing", `grant.merge({"minutes": 0})`, 0, "at least a minute"),
		Entry("by a way the role lacks", `grant.merge({"access": "remote-proxy"})`, 0, "access"),
		Entry("with another reason", `grant.merge({"reason": "OPS-2"})`, 0, "reason"),
		Entry("with a field there is not", `grant.merge({"role": "admin"})`, 0, "transform.grant"),
		Entry("that fails", `grant.nothing`, 0, "transform.grant"),
	)

	It("never gives away the credential that somebody asked a proxy to keep", func() {
		policy = document + "  transform: {grant: 'grant.merge({\"access\": \"install\"})'}\n"
		_, err := b.Request(ctx, ada, wish("logs"))
		Expect(err).To(refused("access"))
	})

	It("runs the policy's transform and then the role's, and refuses both where nothing can", func() {
		policy = strings.Replace(document, "approval: self, ", "approval: self, transform: {grant: 'grant.merge({\"minutes\": grant.minutes - 1})'}, ", 1) + "  transform: {grant: 'grant.merge({\"minutes\": 10})'}\n"
		Expect(request("logs").Duration).To(Equal(9 * time.Minute))
		options.Transform = nil
		b, _ = broker.New(options)
		_, err := b.Request(ctx, ada, wish("logs"))
		Expect(err).To(refused("transform.grant"))
	})

	It("does not happen when it cannot be recorded", func() {
		grant := request("logs")
		_, err := database.Exec(`CREATE TRIGGER full BEFORE INSERT ON access_events BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
		Expect(err).NotTo(HaveOccurred())
		_, err = redeem(grant.ID)
		Expect(err).To(MatchError(ContainSubstring("disk full")))
		_, err = b.Request(ctx, ada, wish("logs"))
		Expect(err).To(MatchError(ContainSubstring("disk full")))
		_, err = database.Exec(`DROP TRIGGER full`)
		Expect(err).NotTo(HaveOccurred())
		held, err := b.Held(ctx, ada)
		Expect(err).NotTo(HaveOccurred())
		Expect(held).To(ConsistOf(HaveField("State", broker.Approved)), "neither step took effect")
	})

	It("leaves a record that cannot be changed", func() {
		grant := request("logs")
		_, err := database.Exec(`INSERT INTO access_revocations VALUES (1, 1, 'google', 'grace', 'ada', '')`)
		Expect(err).NotTo(HaveOccurred())
		for _, statement := range []string{`UPDATE access_events SET subject = 'x'`, `DELETE FROM access_events`, `DELETE FROM access_grants`, `DELETE FROM access_revocations`} {
			_, err := database.Exec(statement)
			Expect(err).To(MatchError(ContainSubstring("append-only")), statement)
		}
		Expect(events(grant.ID)).To(Equal([]string{"requested ada"}))
	})

	It("is decided once when steps race", func() {
		for range 25 {
			grant := request("admin")
			_, err := b.Confirm(ctx, ada, grant.ID, tap)
			Expect(err).NotTo(HaveOccurred())
			var racing sync.WaitGroup
			racing.Go(func() { _, _ = b.Approve(ctx, grace, grant.ID, 0, tap) })
			racing.Go(func() { _ = b.Revoke(ctx, ada, grant.ID) })
			racing.Wait()
			history := events(grant.ID)
			Expect(history[len(history)-1]).To(Equal("revoked ada"), "nothing follows a revocation: %v", history)
			_, err = redeem(grant.ID)
			Expect(err).To(refused("revoked"))
		}
		grant, won := request("logs"), make(chan bool, 8)
		var racing sync.WaitGroup
		for range cap(won) {
			racing.Go(func() { _, err := redeem(grant.ID); won <- err == nil })
		}
		racing.Wait()
		close(won)
		times := 0
		for one := range won {
			if one {
				times++
			}
		}
		Expect(times).To(Equal(1))
	})

	It("can be for a workload, which has no device", func() {
		policy = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: staging}
spec:
  callers: workloads
  principals: [{provider: github, subject: "repo:acme/app:*"}]
  roles: [{name: models, openai: {credential: a, models: [b]}, approval: auto, access: [remote-proxy]}]
`
		job := &identity.Caller{Provider: "github", Subject: "repo:acme/app:ref"}
		grant, err := b.Request(ctx, job, broker.Wish{Policy: "staging", Role: "models", Duration: 10 * time.Minute})
		Expect(err).NotTo(HaveOccurred())
		Expect(b.Redeem(ctx, job, grant.ID, "")).To(HaveField("Until", now.Add(10*time.Minute)))
	})

	Describe("that a workload has by exchanging its token", func() {
		const workloads = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: gateways}
spec:
  callers: workloads
  principals: [{provider: cluster, subject: "system:serviceaccount:ai:*"}]
  roles:
    - {name: orders, oidc: {audience: "https://orders.example.com"}, approval: auto, access: [install]}
    - {name: brief, oidc: {audience: "https://brief.example.com"}, approval: auto, maxDuration: 6m, access: [install]}
    - {name: models, openai: {credential: a, models: [b]}, approval: auto, access: [remote-proxy]}
    - {name: buckets, aws: {role: "arn:aws:iam::123456789012:role/reader", region: eu-west-1}, approval: auto, access: [install]}
`
		pod := &identity.Caller{Provider: "cluster", Subject: "system:serviceaccount:ai:gateway"}
		BeforeEach(func() {
			policy = workloads
			b.Opens = func(role *access.Role) []credential.Access { return role.Access }
		})
		exchange := func(role string) *broker.Lease {
			GinkgoHelper()
			lease, err := b.Exchange(ctx, pod, role)
			Expect(err).NotTo(HaveOccurred())
			return lease
		}

		It("is one for an hour of credentials, and then the next", func() {
			first := exchange("orders")
			Expect(first.Until).To(Equal(now.Add(15 * time.Minute)))
			Expect(first.Grant).To(MatchFields(IgnoreExtras, Fields{"Policy": Equal("gateways"), "Role": Equal("orders"), "Access": Equal(credential.Install), "State": Equal(broker.Active), "Ends": Equal(now.Add(time.Hour)), "Requester": Equal(&identity.Caller{Provider: "cluster", Subject: pod.Subject, Claims: jwt.MapClaims{}})}))
			grants := map[string]int{}
			for range 24 * 60 / 14 {
				now = now.Add(14 * time.Minute)
				lease := exchange("orders")
				Expect(lease.Until).To(Equal(now.Add(15*time.Minute)), "a credential for less would be asked for again at once")
				grants[lease.Grant.ID]++
			}
			Expect(len(grants)).To(BeNumerically("<=", 26), "in a day")
			Expect(events(first.Grant.ID)).To(Equal([]string{"requested " + pod.Subject, "redeemed " + pod.Subject, "renewed " + pod.Subject, "renewed " + pod.Subject, "renewed " + pod.Subject, "expired "}))
		})

		It("is not longer than the role allows, and is used while half of it is left", func() {
			first := exchange("brief")
			Expect(first.Until).To(Equal(now.Add(6 * time.Minute)))
			now = now.Add(3 * time.Minute)
			Expect(exchange("brief").Grant.ID).To(Equal(first.Grant.ID))
			now = now.Add(time.Second)
			Expect(exchange("brief").Grant.ID).NotTo(Equal(first.Grant.ID))
		})

		It("is another once the role is, and is asked of the rules each time", func() {
			first := exchange("orders")
			policy = strings.Replace(workloads, "https://orders.example.com", "https://orders2.example.com", 1)
			second := exchange("orders")
			Expect(second.Grant.ID).NotTo(Equal(first.Grant.ID))
			Expect(second.Role.OIDC.Audience).To(Equal("https://orders2.example.com"))
			policy = strings.Replace(policy, "spec:\n", "spec:\n  policy: '@id(\"closed\") forbid (principal, action == Action::\"access:renew\", resource);'\n", 1)
			Expect(b.Exchange(ctx, pod, "orders")).Error().To(refused("gateways/closed"))
		})

		It("does not come back for the rest of its time after somebody revoked it, but does after the workload gave it back", func() {
			first := exchange("orders")
			Expect(b.Revoke(ctx, pod, first.Grant.ID)).To(Succeed())
			second := exchange("orders")
			Expect(second.Grant.ID).NotTo(Equal(first.Grant.ID))
			admins["grace"] = true
			Expect(b.RevokeAll(ctx, grace, broker.Whose{Person: pod.Subject})).To(HaveField("Grants", HaveLen(1)))
			Expect(b.Exchange(ctx, pod, "orders")).Error().To(refused("was revoked"))
			exchange("brief")
			now = now.Add(time.Hour)
			exchange("orders")
		})

		It("is one that a transform makes shorter, and none where it chooses a proxy", func() {
			policy = strings.Replace(workloads, "spec:\n", "spec:\n  transform: {grant: 'grant.merge({\"minutes\": 20})'}\n", 1)
			Expect(exchange("orders").Grant.Ends).To(Equal(now.Add(20 * time.Minute)))
			policy = strings.Replace(workloads, "access: [install]}\n    - {name: brief", "access: [install, remote-proxy], transform: {grant: 'grant.merge({\"access\": \"remote-proxy\"})'}}\n    - {name: brief", 1)
			loose, err := access.Decode([]byte(policy))
			Expect(err).NotTo(HaveOccurred())
			b.Policies = func(context.Context) ([]access.AccessPolicy, error) { return []access.AccessPolicy{*loose}, nil }
			other := &identity.Caller{Provider: "cluster", Subject: "system:serviceaccount:ai:other"}
			Expect(b.Exchange(ctx, other, "orders")).Error().To(refused("transform.grant changes the access"))
			Expect(b.Held(ctx, other)).To(BeEmpty())
		})

		DescribeTable("is refused, and leaves nothing behind", func(caller *identity.Caller, role, why string) {
			Expect(b.Exchange(ctx, caller, role)).Error().To(refused(why))
			var rows int
			Expect(database.QueryRow(`SELECT count(*) FROM access_grants`).Scan(&rows)).To(Succeed())
			Expect(rows).To(BeZero())
		},
			Entry("to a person", ada, "orders", "only a workload"),
			Entry("to nobody", nil, "orders", "only a workload"),
			Entry("to another workload", &identity.Caller{Provider: "cluster", Subject: "system:serviceaccount:shop:x"}, "orders", `role "orders" is not offered to them`),
			Entry("to one of the same name elsewhere", &identity.Caller{Provider: "elsewhere", Subject: "system:serviceaccount:ai:gateway"}, "orders", `role "orders" is not offered to them`),
			Entry("for a role that there is not", pod, "missing", `role "missing" is not offered to them`),
			Entry("for one of the gateway's, so that no gateway gets a pass", pod, "models", "gives no credential away"),
			Entry("for AWS", pod, "buckets", "is not one token"),
		)
	})
})
