package policy_test

import (
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/flanksource/telltale/pkg/proxy/policy"
)

var _ = Describe("selectors", func() {
	all := []policy.Selectable{
		{Name: "writing-key", Type: "anthropic", Labels: map[string]string{"gateway": "ai", "tier": "prod"}},
		{Name: "orders", Type: "http", Labels: map[string]string{"gateway": "ai"}},
		{Name: "orders-old", Type: "http", Labels: map[string]string{"gateway": "old"}},
		{Name: "bare", Type: "http"},
	}
	picked := func(selectors ...policy.ConnectionSelector) []string {
		names := []string{}
		for _, one := range all {
			if slices.ContainsFunc(selectors, func(s policy.ConnectionSelector) bool { return s.Matches(one) }) {
				names = append(names, one.Name)
			}
		}
		return names
	}
	by := func(s policy.Selector) policy.ConnectionSelector { return policy.ConnectionSelector{Selector: s} }
	expression := func(operator metav1.LabelSelectorOperator, values ...string) policy.Selector {
		return policy.Selector{MatchExpressions: []policy.LabelExpression{{Key: "gateway", Operator: operator, Values: values}}}
	}

	DescribeTable("picks", func(want []string, selectors ...policy.ConnectionSelector) {
		for _, one := range selectors {
			Expect(one.Validate()).To(Succeed())
		}
		Expect(picked(selectors...)).To(Equal(want))
	},
		Entry("by a label", []string{"writing-key", "orders"}, by(policy.Selector{MatchLabels: map[string]string{"gateway": "ai"}})),
		Entry("by every label of an entry", []string{"writing-key"}, by(policy.Selector{MatchLabels: map[string]string{"gateway": "ai", "tier": "prod"}})),
		Entry("by a label and a type", []string{"orders"}, policy.ConnectionSelector{Selector: policy.Selector{MatchLabels: map[string]string{"gateway": "ai"}}, Types: []string{"http"}}),
		Entry("by a label and a name", []string{"orders"}, by(policy.Selector{MatchLabels: map[string]string{"gateway": "ai"}, Names: []string{"orders*"}})),
		Entry("by one entry or another", []string{"writing-key", "bare"}, by(policy.Selector{Names: []string{"bare"}}), by(policy.Selector{MatchLabels: map[string]string{"tier": "prod"}})),
		Entry("by an expression", []string{"writing-key", "orders", "orders-old"}, by(expression(metav1.LabelSelectorOpExists))),
		Entry("by a type alone", []string{"writing-key"}, policy.ConnectionSelector{Types: []string{"anthropic"}}),
		Entry("all of them, when told so", []string{"writing-key", "orders", "orders-old", "bare"}, by(policy.Selector{All: true})),
		Entry("no resource by a reference to a plugin", []string{}, policy.ConnectionSelector{Refs: []string{"connection://acme/orders"}}),
	)

	DescribeTable("refuses, and never picks by,", func(want string, s policy.ConnectionSelector) {
		Expect(s.Validate()).To(MatchError(ContainSubstring(want)))
	},
		Entry("an empty entry", "at least one of", policy.ConnectionSelector{}),
		Entry("all with something else", "all cannot be combined", by(policy.Selector{All: true, Names: []string{"a"}})),
		Entry("an operator that there is not", "not a valid label selector operator", by(expression("Matches", "x"))),
		Entry("an operator without its values", `matchExpressions[0] of "gateway"`, by(expression(metav1.LabelSelectorOpIn))),
		Entry("a label that cannot be", "matchLabels", by(policy.Selector{MatchLabels: map[string]string{"a b": "c"}})),
		Entry("a broken glob", "names[0]", by(policy.Selector{Names: []string{"[a"}})),
		Entry("a blank name", "names[0] must not be blank", by(policy.Selector{Names: []string{" "}})),
		Entry("a blank type", "types[0] must not be blank", policy.ConnectionSelector{Types: []string{""}}),
		Entry("a reference with labels", "entry of their own", policy.ConnectionSelector{Selector: policy.Selector{All: true}, Refs: []string{"connection://acme/billing"}}),
		Entry("a reference to a resource", "connection of a plugin", policy.ConnectionSelector{Refs: []string{"connection://orders"}}),
		Entry("a reference to something else", "connection of a plugin", policy.ConnectionSelector{Refs: []string{"https://acme/billing"}}),
	)

	It("picks nothing by a selector that does not hold", func() {
		Expect(picked(policy.ConnectionSelector{}, by(expression("Matches", "x")), by(policy.Selector{Names: []string{"[a"}}))).To(BeEmpty())
		Expect(policy.Selector{}.Matches(all[0])).To(BeFalse())
		Expect(policy.Selector{}.Validate()).To(MatchError(ContainSubstring("at least one of")))
	})
})
