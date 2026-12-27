package vault_test

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/network"
)

func TestVault(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault network")
}

var _ = Describe("a vault network", func() {
	ctx := context.Background()
	begin := func(environment ledger.Environment, name string) vault.Organization {
		GinkgoHelper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		point, err := vault.Point(key.Public())
		Expect(err).NotTo(HaveOccurred())
		witness, err := ledger.NewCosigner("witness", ledger.NewSeed(), time.Now)
		Expect(err).NotTo(HaveOccurred())
		o, err := client.Begin{Environment: environment, Genesis: vault.Genesis{Organization: name, Need: 1, Admins: []vault.Admin{{Name: "admin", Key: point}}}, Seed: ledger.NewSeed(), Witnesses: []string{witness.VerifierKey()}, Need: 1, Now: time.Now()}.Make()
		Expect(err).NotTo(HaveOccurred())
		return *o
	}

	It("never lets a production ledger trust an emulator, or stand beside a test one", func() {
		emulated := network.Start(ctx, "acme").Emulated
		production := vault.Network{Organizations: []vault.Organization{begin(ledger.Production, "acme")}}
		Expect(production.Validate()).To(Succeed())
		production.Emulated = emulated
		Expect(production.Validate()).To(MatchError(ContainSubstring("a production ledger does not accept emulated roots")))
		mixed := vault.Network{Organizations: []vault.Organization{begin(ledger.Production, "acme"), begin(ledger.Test, "partner")}}
		Expect(mixed.Validate()).To(MatchError(ContainSubstring("is not a production ledger like the others")))
	})

	It("refuses a genesis that was changed", func() {
		o := begin(ledger.Test, "acme")
		other := begin(ledger.Test, "acme")
		o.First = other.First
		changed := vault.Network{Organizations: []vault.Organization{o}}
		Expect(changed.Validate()).To(MatchError(ContainSubstring("is not the one that is trusted")))
	})

	It("enrols a device only with evidence for its own keys", func() {
		o := network.Start(ctx, "acme")
		member := func(name string) vault.Member {
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			Expect(err).NotTo(HaveOccurred())
			point, err := vault.Point(key.Public())
			Expect(err).NotTo(HaveOccurred())
			share, err := ecdh.P256().GenerateKey(rand.Reader)
			Expect(err).NotTo(HaveOccurred())
			return vault.Member{Organization: "acme", Name: name, Role: vault.RoleDevice, Person: "alice", SignKey: point, ShareKey: share.PublicKey().Bytes()}
		}
		record := func(m vault.Member) error {
			draft, err := client.Enrol(o.Admin, m)
			Expect(err).NotTo(HaveOccurred())
			return draft.Record(ctx, o.Admin)
		}
		mac := member("alice-mac")
		mac.Device = o.Attest(mac, vault.MacOS)
		Expect(record(mac)).To(Succeed())

		borrowed := member("alice-iphone")
		borrowed.Device = mac.Device
		Expect(record(borrowed)).To(MatchError(ContainSubstring("the App Attest object is for another challenge")))
		insecure := member("old-mac")
		insecure.Device = o.Attest(insecure, vault.Simulated)
		insecure.Device.Platform = vault.MacOS
		Expect(record(insecure)).To(MatchError(ContainSubstring("does not have full security mode")))
		bare := member("bare")
		Expect(record(bare)).To(MatchError(ContainSubstring("devices need a person and an attestation")))
	})

	It("shows a reader who does not say who they are nothing", func() {
		o := network.Start(ctx, "acme")
		_, err := (&ledger.Client{URL: o.Organizations[0].URL}).Entries(ctx, 0)
		Expect(err).To(MatchError(ContainSubstring("say who reads the ledger")))
		stranger, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		node, err := vault.NewNode(vault.NodeOptions{Network: o.Network, Signer: vault.Signer{Name: "acme/admin", Key: stranger}, Directory: GinkgoT().TempDir()})
		Expect(err).NotTo(HaveOccurred())
		_, err = node.Sync(ctx)
		Expect(err).To(MatchError(ContainSubstring("nothing shows that this is acme/admin")))
	})
})
