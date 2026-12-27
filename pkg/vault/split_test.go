package vault_test

import (
	"context"
	"net/http/httptest"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

var _ = Describe("who runs a ledger, with the key of a vault that is a witness", func() {
	It("cannot show two versions that both have enough witnesses", func() {
		ctx := context.Background()
		s := serve(ctx, "acme", "partner")
		b := s.books
		b.everybody()
		b.witnessed = func(vault.Where, ledger.Quorum) (time.Time, error) { return b.now, nil }
		p := example()
		p.Spec.Witnesses = witnesses
		b.apply("acme", p, admins("acme", "partner")...)
		state := b.state()
		quorum, needed := state.Quorum(&state.InForce[theSecret].Body, "partner", true)
		Expect(needed).To(BeTrue())

		seed := ledger.NewSeed()
		asked := map[string]ledger.Asked{}
		// version is one of the partner's ledger. Acme's vault keeps what it signed,
		// and the partner's starts without it.
		honest := map[string]string{}
		version := func(texts ...string) []byte {
			log := must(ledger.OpenLog(ledger.Options{Environment: ledger.Test, Organization: "partner", Directory: GinkgoT().TempDir(), Seed: seed, Now: func() time.Time { return b.now },
				Witnesses: func([]ledger.Entry) map[string]ledger.Asked { return asked }}))
			for _, id := range []string{"acme/acme-aws-1", "partner/partner-aws"} {
				if honest[id] == "" || id == "partner/partner-aws" {
					directory := GinkgoT().TempDir()
					cosigner := must(ledger.NewCosigner(id, b.signers[id].Key, func() time.Time { return b.now }))
					server := httptest.NewServer(must(ledger.NewWitness(cosigner, []string{log.Key()}, directory+"/witnessed.jsonl")))
					DeferCleanup(server.Close)
					honest[id] = server.URL
				}
				asked[id] = ledger.Asked{Point: must(vault.Point(b.signers[id].Key.Public())), Submit: ledger.SubmitTo(nil, honest[id])}
			}
			for _, text := range texts {
				must(log.Append(ctx, ledger.NewEntry([]string{"acme", "partner"}, []byte(text))))
			}
			return must(log.Checkpoint(ctx, nil))
		}
		origin := ledger.Origin(ledger.Test, "partner")
		Expect(quorum.Current(origin, version("genesis", "dan-mac is suspended"), b.now, time.Minute)).To(Succeed())
		Expect(quorum.Current(origin, version("genesis", "something else"), b.now, time.Minute)).To(MatchError(ledger.ErrUnwitnessed))
	})
})
