package main

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/provision"
)

// upgradeSpecs follow the order that docs/vault.md gives. The key's policy comes
// after the resharing, which observers of the older policy still have to allow.
func upgradeSpecs(ctx context.Context, world func() *world) {
	It("moves vaults to a new release", func() {
		w := world()
		second := map[string]string{"4": strings.Repeat("b4", 48), "12": strings.Repeat("d2", 48)}
		next := *w.document
		next.Spec.Revision++
		next.Spec.Trust = slices.Clone(next.Spec.Trust)
		next.Spec.Trust[0].Measurements = append(slices.Clone(next.Spec.Trust[0].Measurements), policy.Measurement{Release: "v2.0.0", PCRs: second})
		w.document = &next

		By("the policy")
		w.apply(ctx, &next)
		By("sharing again")
		version := must(w.people["acme/admin-1"].node.Sync(ctx)).Envelopes["github-app-key"].Body.Version
		reshare := w.ask(ctx, "acme/admin-1", client.Wish{Secret: "github-app-key", Operation: "reshare", Reason: "a new release"})
		Expect(w.allow(ctx, "acme/admin-1", reshare, "acme/alice-iphone", "partner/carol-iphone")).To(MatchJSON(fmt.Sprintf(`{"version":%d}`, version+1)))
		By("the accounts")
		for _, name := range slices.Sorted(maps.Keys(w.clouds)) {
			c := w.clouds[name]
			c.made.Need = must(provision.Needs(c.name[strings.Index(c.name, "/")+1:], &next))
			plan := must(c.made.Plan(ctx))
			Expect(plan.Stack.Changes).To(ContainElement(And(HaveField("LogicalID", "Key"), HaveField("Action", "Modify"))))
			made := must(c.made.Apply(ctx, plan))
			Expect(made.AWS).To(Equal(c.AWS))
			w.again(ctx, name)
		}
		By("the machines")
		for _, c := range w.clouds {
			w.front.Reboot(c.instance, second)
		}
		w.allow(ctx, "acme/deploy-job", w.ask(ctx, "acme/deploy-job", tokenWish), "acme/alice-iphone", "partner/carol-iphone")
	})
}
