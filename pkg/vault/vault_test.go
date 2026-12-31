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
		o, err := client.Begin{Environment: environment, Genesis: vault.Genesis{Organization: name, Need: 1, Admins: []vault.Admin{{Name: "admin", Key: point}}}, Seed: ledger.NewSeed(), Now: time.Now()}.Make()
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
		Expect(record(bare)).To(MatchError(ContainSubstring("devices need a person and what they are")))
	})

	It("enrols a Mac without Apple's evidence, and nothing else without it", func() {
		o := network.Start(ctx, "acme")
		member := func(name string, device vault.Device) vault.Member {
			sign, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			Expect(err).NotTo(HaveOccurred())
			point, err := vault.Point(sign.Public())
			Expect(err).NotTo(HaveOccurred())
			share, err := ecdh.P256().GenerateKey(rand.Reader)
			Expect(err).NotTo(HaveOccurred())
			return vault.Member{Organization: "acme", Name: name, Role: vault.RoleDevice, Person: "alice", SignKey: point, ShareKey: share.PublicKey().Bytes(), Device: &device}
		}
		record := func(m vault.Member) error {
			draft, err := client.Enrol(o.Admin, m)
			Expect(err).NotTo(HaveOccurred())
			return draft.Record(ctx, o.Admin)
		}
		mac := member("alice-mac", vault.Device{Platform: vault.MacOS})
		Expect(record(mac)).To(Succeed())
		Expect(mac.Device.Attested()).To(BeFalse())
		Expect(mac.Caution()).To(ContainSubstring("no proof from Apple"))
		Expect(record(member("alice-iphone", vault.Device{Platform: vault.IOS}))).To(MatchError(ContainSubstring("only a Mac can be without")))
		Expect(record(member("other-mac", vault.Device{Platform: vault.MacOS, AppID: "TEAM.com.example.vault"}))).To(MatchError(ContainSubstring("nothing shows that")))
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
