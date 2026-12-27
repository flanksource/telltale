// Package network runs one organization's ledger and witness inside a test,
// for what needs no cloud.
package network

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"net/http/httptest"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
)

// AppID is that of the app on every device.
const AppID = "TEAM.com.example.vault"

// Organization is one that runs.
type Organization struct {
	*vault.Network
	Name  string
	Apple *authority.Authority
	// Admin signs alone.
	Admin *vault.Node
	Key   *ecdsa.PrivateKey
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

// Start runs a test ledger with one administrator, named admin.
func Start(ctx context.Context, name string) *Organization {
	GinkgoHelper()
	o := &Organization{Name: name, Apple: must(authority.New("apple")), Key: must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))}
	seed, cosigner := ledger.NewSeed(), must(ledger.NewCosigner("witness", ledger.NewSeed(), time.Now))
	witness := httptest.NewServer(must(ledger.NewWitness(cosigner, []string{must(ledger.Key(ledger.Origin(ledger.Test, name), seed))}, filepath.Join(GinkgoT().TempDir(), "witness"))))
	DeferCleanup(witness.Close)
	server := httptest.NewUnstartedServer(nil)
	genesis := vault.Genesis{Organization: name, Need: 1, Admins: []vault.Admin{{Name: "admin", Key: must(vault.Point(o.Key.Public()))}}}
	made := must(client.Begin{Environment: ledger.Test, Genesis: genesis, Seed: seed, URL: "http://" + server.Listener.Addr().String(), Witnesses: []string{cosigner.VerifierKey()}, Need: 1, Now: time.Now()}.Make())
	o.Network = &vault.Network{Organizations: []vault.Organization{*made}, Emulated: &vault.Emulated{Nitro: string(o.Apple.PEM()), Apple: string(o.Apple.PEM()), Web: string(o.Apple.PEM())}}
	log := must(ledger.OpenLog(ledger.Options{Environment: ledger.Test, Organization: name, Directory: GinkgoT().TempDir(), Seed: seed, Keys: made.Ledger.Witnesses, Need: 1, Refresh: time.Millisecond, Witnesses: map[string]ledger.Submit{"witness": ledger.SubmitTo(nil, witness.URL)}}))
	must(log.Append(ctx, made.First))
	server.Config.Handler = ledger.Handler{Log: log, Admit: o.Admit(log, name), Reader: o.Reader(made.Ledger.Origin, time.Now)}
	server.Start()
	DeferCleanup(server.Close)
	o.Admin = must(vault.NewNode(vault.NodeOptions{Network: o.Network, Signer: vault.Signer{Name: name + "/admin", Key: o.Key}, Directory: GinkgoT().TempDir()}))
	return o
}

// Device enrols one of a person, and gives its node and its key for shares.
func (o *Organization) Device(ctx context.Context, name, person string) (*vault.Node, *ecdh.PrivateKey) {
	GinkgoHelper()
	key, share := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader)), must(ecdh.P256().GenerateKey(rand.Reader))
	member := vault.Member{Organization: o.Name, Name: name, Role: vault.RoleDevice, Person: person, SignKey: must(vault.Point(key.Public())), ShareKey: share.PublicKey().Bytes()}
	member.Device = o.Attest(member, vault.Simulated)
	draft := must(client.Enrol(o.Admin, member))
	Expect(draft.Record(ctx, o.Admin)).To(Succeed())
	return must(vault.NewNode(vault.NodeOptions{Network: o.Network, Signer: vault.Signer{Name: member.ID(), Key: key}, Member: &draft.Signed, Directory: GinkgoT().TempDir()})), share
}

// Attest is what Apple would say of a device with a member's keys.
func (o *Organization) Attest(member vault.Member, platform vault.Platform) *vault.Device {
	GinkgoHelper()
	object := must(o.Apple.Apple(authority.App{ID: AppID, ClientDataHash: must(member.ClientDataHash()), Mac: platform == vault.MacOS, Category: 4, At: time.Now()}))
	return &vault.Device{Platform: platform, AppID: AppID, Attestation: object}
}
