package cedar_test

import (
	cedargo "github.com/cedar-policy/cedar-go"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
)

var _ = Describe("policies within others", func() {
	const open, closed = `permit (principal, action, resource);`, `forbid (principal, action, resource);`
	load := func(id, rule string) *cedar.Policies {
		GinkgoHelper()
		loaded, err := cedar.Load(id, []byte(`@id("`+id+`") `+rule))
		Expect(err).NotTo(HaveOccurred())
		return loaded
	}
	decide := func(policies *cedar.Policies) cedar.Decision {
		return policies.Decide(nil, cedargo.Request{Principal: cedargo.NewEntityUID("User", "ada"), Action: cedargo.NewEntityUID("Action", "read"), Resource: cedargo.NewEntityUID("Path", "/")})
	}

	It("are allowed only what each of them allows, with the rules of all", func() {
		Expect(decide(load("own", open).Within(load("policy", open), load("deployed", open)))).To(Equal(cedar.Decision{Allow: true, Rules: []string{"deployed", "own", "policy"}}))
		Expect(decide(load("own", open).Within(load("policy", closed)))).To(Equal(cedar.Decision{Rules: []string{"policy"}}))
		Expect(decide(load("own", open).Within(cedar.New())).Allow).To(BeFalse(), "a permit does not reach the level above")
		Expect(decide(cedar.New().Within(load("policy", open))).Allow).To(BeFalse(), "nor the one below")
	})

	It("stay within them when rules are added, on either side", func() {
		inner := load("own", open).Within(load("policy", closed))
		added, err := inner.With("more/", load("a", open))
		Expect(err).NotTo(HaveOccurred())
		Expect(decide(added)).To(Equal(cedar.Decision{Rules: []string{"policy"}}))
		added, err = cedar.New().With("more/", inner)
		Expect(err).NotTo(HaveOccurred())
		Expect(decide(added)).To(Equal(cedar.Decision{Rules: []string{"policy"}}))
	})

	It("know a database by its name where any of them does", func() {
		named := load("policy", `forbid (principal, action, resource in D1DatabaseName::"orders");`)
		Expect(load("own", open).ByName()).To(BeFalse())
		Expect(load("own", open).Within(named).ByName()).To(BeTrue())
	})
})
