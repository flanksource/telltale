package access_test

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

func person(name string, groups ...any) *identity.Caller {
	return &identity.Caller{Provider: "google", Subject: name, Client: "https://telltale.example.com/cli",
		Claims: jwt.MapClaims{"email": name + "@example.com", "email_verified": true, "groups": groups}}
}

const (
	engineering = "engineering@example.com"
	owners      = "platform-owners@example.com"
)

var _ = Describe("a grant", func() {
	ada, grace := person("ada", engineering), person("grace", owners)
	ask := func(role string, way credential.Access) access.Ask {
		return access.Ask{Action: access.ActionRequest, Role: role, Caller: ada, Reason: "OPS-1 deploy", Duration: time.Hour, Access: way}
	}
	decide := func(document string, ask access.Ask) (cedar.Decision, error) {
		GinkgoHelper()
		policy := decode(document)
		Expect(policy.Validate()).To(Succeed())
		return policy.Decide(nil, ask)
	}

	It("is offered to those the policy is for", func() {
		policy := decode(engineers())
		Expect(policy.Offers(ada)).To(HaveLen(12))
		Expect(policy.Offers(grace)).To(BeEmpty())
		Expect(policy.Offers(nil)).To(BeEmpty())
		job := person("ada", engineering)
		job.Client = ""
		Expect(policy.Offers(job)).To(BeEmpty(), "a workload with a person's claims")
		workloads := decode(strings.Replace(engineers(), "spec:\n", "spec:\n  callers: workloads\n", 1))
		Expect(workloads.Offers(job)).To(HaveLen(12))
		Expect(workloads.Offers(ada)).To(BeEmpty(), "a person in a policy for workloads")
	})

	It("is allowed within its typed role, without a rule that permits it", func() {
		for role, way := range map[string]credential.Access{"claude": credential.RemoteProxy, "aws-staging": credential.LocalProxy, "gke-admin": ""} {
			Expect(decide(engineers(), ask(role, way))).To(Equal(cedar.Decision{Allow: true, Rules: []string{"telltale/role"}}), role)
		}
	})

	It("is refused by a rule for every role, whatever the target", func() {
		for role, way := range map[string]credential.Access{"cluster-admin": credential.LocalProxy, "gke-admin": "", "break-glass": ""} {
			vague := ask(role, way)
			vague.Reason = "because"
			Expect(decide(engineers(), vague)).To(Equal(cedar.Decision{Rules: []string{"engineers/tickets"}}), role)
		}
	})

	DescribeTable("is narrowed by Cedar and never widened", func(policy string, minutes int, allowed bool) {
		wanted := ask("r", credential.LocalProxy)
		wanted.Duration = time.Duration(minutes) * time.Minute
		document := one(sample["aws"].target+", "+settle(access.Self)+", access: [local-proxy], policy: '"+policy+"'", "")
		decision, err := decide(document, wanted)
		if minutes > 60 {
			Expect(err).To(MatchError(ContainSubstring("can last up to 1h")))
			return
		}
		Expect(err).NotTo(HaveOccurred())
		Expect(decision.Allow).To(Equal(allowed))
	},
		Entry("a permit is then the only way", `@id("a") permit (principal, action == Action::"access:request", resource) when { context.minutes <= 30 };`, 30, true),
		Entry("and refuses what it does not cover", `@id("a") permit (principal, action == Action::"access:request", resource) when { context.minutes <= 30 };`, 31, false),
		Entry("a permit of requests leaves grants alone", `@id("a") permit (principal, action in Action::"read", resource);`, 60, true),
		Entry("a forbid wins", `@id("a") permit (principal, action, resource); @id("b") forbid (principal, action == Action::"access:request", resource);`, 5, false),
		Entry("no permit goes past the role", `@id("a") permit (principal, action, resource);`, 61, false),
	)

	It("needs each of the deployment, the policy and the role to permit it", func() {
		const (
			short = `permit (principal, action == Action::"access:request", resource) when { context.minutes <= 30 };`
			open  = `permit (principal, action, resource);`
		)
		decides := func(deployment, every, own string) cedar.Decision {
			GinkgoHelper()
			loaded, err := cedar.Load("policy.cedar", []byte(`@id("deployed") `+deployment))
			Expect(err).NotTo(HaveOccurred())
			policy := decode(one(sample["aws"].target+", "+settle(access.Self)+`, access: [local-proxy], policy: '@id("own") `+own+`'`, `  policy: '@id("every") `+every+"'\n"))
			Expect(policy.Validate()).To(Succeed())
			decision, err := policy.Decide(loaded, ask("r", credential.LocalProxy))
			Expect(err).NotTo(HaveOccurred())
			return decision
		}
		Expect(decides(open, open, open)).To(Equal(cedar.Decision{Allow: true, Rules: []string{"deployed", "test/every", "test/r/own"}}))
		Expect(decides(short, open, open).Allow).To(BeFalse())
		Expect(decides(open, short, open).Allow).To(BeFalse(), "a role widens what its policy narrowed")
		Expect(decides(open, open, short).Allow).To(BeFalse())
	})

	It("is explained with every field in every row, so that a table shows them", func() {
		explained, err := decode(engineers()).Explain()
		Expect(err).NotTo(HaveOccurred())
		Expect(explained).To(HaveLen(12))
		Expect(explained[9]).To(Equal(access.Explanation{
			Policy: "engineers", Role: "gke-admin", Target: "gcp", Callers: access.People, Approval: access.TwoMan, Access: "the person's own account",
			MaxDuration: "1h", Privileged: true, Unenforced: "agents-delete-nothing, transform",
		}))
		first, err := json.Marshal(explained[0])
		Expect(err).NotTo(HaveOccurred())
		Expect(string(first)).To(ContainSubstring(`"unenforced":""`))
	})

	It("is refused by the deployment's own rules", func() {
		deployment, err := cedar.Load("policy.cedar", []byte(`@id("closed") forbid (principal, action in [Action::"access:request"], resource) when { principal.groups.contains("`+engineering+`") };`))
		Expect(err).NotTo(HaveOccurred())
		Expect(decode(engineers()).Decide(deployment, ask("claude", credential.RemoteProxy))).To(Equal(cedar.Decision{Rules: []string{"closed"}}))
	})

	DescribeTable("is refused before Cedar is asked", func(change func(*access.Ask), expected string) {
		wanted := ask("aws-staging", credential.LocalProxy)
		change(&wanted)
		_, err := decide(engineers(), wanted)
		Expect(err).To(MatchError(ContainSubstring(expected)))
	},
		Entry("a role that is not there", func(a *access.Ask) { a.Role = "root" }, "not offered"),
		Entry("somebody the policy is not for", func(a *access.Ask) { a.Caller = grace }, "not offered"),
		Entry("nobody", func(a *access.Ask) { a.Caller = nil }, "needs a caller"),
		Entry("another action", func(a *access.Ask) { a.Action = "aws:s3:GetObject" }, "one of access:request"),
		Entry("no reason", func(a *access.Ask) { a.Reason = " " }, "needs a reason"),
		Entry("too long", func(a *access.Ask) { a.Duration = 61 * time.Minute }, "can last up to 1h"),
		Entry("no end", func(a *access.Ask) { a.Duration = 0 }, "can last up to 1h"),
		Entry("a weaker access than the role has", func(a *access.Ask) { a.Access = credential.Install }, `cannot be had by access "install"`),
	)

	It("of a privileged role cannot be had alone by whoever administers the policies", func() {
		role := sample["aws"].target + ", privileged: true, access: [local-proxy], " + settle(access.SelfTwoFactor)
		wanted := ask("r", credential.LocalProxy)
		Expect(decide(one(role, ""), wanted)).To(HaveField("Allow", true))
		wanted.Administers = true
		_, err := decide(one(role, ""), wanted)
		Expect(err).To(MatchError(ContainSubstring("need a two-man role")))
		Expect(decide(one(role+", emergency: true, approvers: [{provider: google}]", ""), wanted)).To(HaveField("Allow", true))
	})

	Describe("that needs another person", func() {
		approve := func(approver, requester *identity.Caller) (cedar.Decision, error) {
			wanted := ask("gke-admin", "")
			wanted.Action, wanted.Caller, wanted.Requester = access.ActionApprove, approver, requester
			return decide(engineers(), wanted)
		}

		It("is approved by one of the approvers", func() {
			Expect(approve(grace, ada)).To(Equal(cedar.Decision{Allow: true, Rules: []string{"telltale/role"}}))
		})

		both := person("ada", engineering, owners)
		elsewhere := person("a-1", owners)
		elsewhere.Provider, elsewhere.Claims["email"] = "github", "Ada@example.com"
		machine := person("robot", owners)
		machine.Client = ""

		DescribeTable("is not approved by", func(approver, requester *identity.Caller, expected string) {
			_, err := approve(approver, requester)
			Expect(err).To(MatchError(ContainSubstring(expected)))
		},
			Entry("an approver who asked for it", both, both, "nobody can approve what they asked for"),
			Entry("the same person, signed in elsewhere", elsewhere, both, "nobody can approve what they asked for"),
			Entry("somebody else who is no approver", person("alan", engineering), ada, "not an approver"),
			Entry("a workload", machine, ada, "only a person"),
			Entry("anybody, for nobody", grace, nil, "needs who it is for"),
			Entry("an approver, for somebody it is not offered to", grace, person("mallory"), "not offered"),
		)

		It("tells Cedar who asked", func() {
			document := strings.Replace(engineers(), "  policy: |\n    @id(\"tickets\")", "  policy: |\n    @id(\"not-for-ada\")\n    forbid (principal, action == Action::\"access:approve\", resource)\n    when { context.requester.email == \"ada@example.com\" };\n\n    @id(\"tickets\")", 1)
			wanted := ask("gke-admin", "")
			wanted.Action, wanted.Caller, wanted.Requester = access.ActionApprove, grace, ada
			Expect(decide(document, wanted)).To(Equal(cedar.Decision{Rules: []string{"engineers/not-for-ada"}}))
		})

		It("has no say over a role that needs none", func() {
			wanted := ask("aws-staging", credential.LocalProxy)
			wanted.Action, wanted.Caller, wanted.Requester = access.ActionApprove, grace, ada
			_, err := decide(engineers(), wanted)
			Expect(err).To(MatchError(ContainSubstring("not one that somebody else approves")))
		})
	})
})
