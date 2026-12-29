// Package federation runs the ledgers of several organizations inside a test, each
// with several administrators, for what needs no cloud.
package federation

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"net/http/httptest"
	"strings"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/network"
)

// Federation is some organizations that know each other. Each has the
// administrators admin-1 and admin-2, and needs both.
type Federation struct {
	*vault.Network
	Apple *authority.Authority
	keys  map[string]*ecdsa.PrivateKey

	servers map[string]*httptest.Server
}

// Close takes an organization's ledger away.
func (f *Federation) Close(organization string) { f.servers[organization].Close() }

func must[T any](value T, err error) T {
	ginkgo.GinkgoHelper()
	gomega.Expect(err).NotTo(gomega.HaveOccurred())
	return value
}

// Start runs the ledger of each organization.
func Start(ctx context.Context, organizations ...string) *Federation {
	ginkgo.GinkgoHelper()
	f := &Federation{Apple: must(authority.New("apple")), keys: map[string]*ecdsa.PrivateKey{}}
	root := string(f.Apple.PEM())
	f.Network = &vault.Network{Apps: []string{network.AppID}, Emulated: &vault.Emulated{Nitro: root, Apple: root, Web: root}}
	servers, seeds := map[string]*httptest.Server{}, map[string][]byte{}
	f.servers = servers
	for _, name := range organizations {
		servers[name], seeds[name] = httptest.NewUnstartedServer(nil), ledger.NewSeed()
		genesis := vault.Genesis{Organization: name, Need: 2}
		for _, admin := range []string{"admin-1", "admin-2"} {
			genesis.Admins = append(genesis.Admins, vault.Admin{Name: admin, Key: must(vault.Point(f.Key(name + "/" + admin).Public()))})
		}
		f.Organizations = append(f.Organizations, *must(client.Begin{Environment: ledger.Test, Genesis: genesis, Seed: seeds[name], URL: "http://" + servers[name].Listener.Addr().String(), Now: time.Now()}.Make()))
	}
	for _, name := range organizations {
		var keeper *vault.Keeper
		log := must(ledger.OpenLog(ledger.Options{Environment: ledger.Test, Organization: name, Directory: ginkgo.GinkgoT().TempDir(), Seed: seeds[name], Refresh: time.Millisecond, Witnesses: func(entries []ledger.Entry) map[string]ledger.Asked { return keeper.Witnesses(entries) }}))
		keeper = must(vault.NewKeeper(vault.KeeperOptions{Network: f.Network, Log: log, Organization: name, Seed: seeds[name], Directory: ginkgo.GinkgoT().TempDir()}))
		must(log.Append(ctx, f.Find(name).First))
		servers[name].Config.Handler = ledger.Handler{Log: log, Admit: keeper.Admit, Reader: keeper.Reader}
		servers[name].Start()
		ginkgo.DeferCleanup(servers[name].Close)
	}
	return f
}

// Key is somebody's, made when it is first asked for.
func (f *Federation) Key(name string) *ecdsa.PrivateKey {
	ginkgo.GinkgoHelper()
	if f.keys[name] == nil {
		f.keys[name] = must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	}
	return f.keys[name]
}

// Node is somebody's own, with copies of its own.
func (f *Federation) Node(name string, member *vault.Signed) *vault.Node {
	ginkgo.GinkgoHelper()
	return must(vault.NewNode(vault.NodeOptions{Network: f.Network, Signer: vault.Signer{Name: name, Key: f.Key(name)}, Member: member, Directory: ginkgo.GinkgoT().TempDir()}))
}

// Enrol has both administrators sign a member.
func (f *Federation) Enrol(ctx context.Context, member vault.Member) *vault.Signed {
	ginkgo.GinkgoHelper()
	admin := f.Node(member.Organization+"/admin-1", nil)
	d := must(client.Enrol(admin, member))
	gomega.Expect(d.Signed.Sign(vault.Signer{Name: member.Organization + "/admin-2", Key: f.Key(member.Organization + "/admin-2")})).To(gomega.Succeed())
	gomega.Expect(d.Record(ctx, admin)).To(gomega.Succeed())
	return &d.Signed
}

// NewDevice is a device that nobody enrolled yet.
func (f *Federation) NewDevice(name, person string) (vault.Member, *ecdh.PrivateKey) {
	ginkgo.GinkgoHelper()
	organization, short, _ := strings.Cut(name, "/")
	share := must(ecdh.P256().GenerateKey(rand.Reader))
	m := vault.Member{Organization: organization, Name: short, Role: vault.RoleDevice, Person: person, SignKey: must(vault.Point(f.Key(name).Public())), ShareKey: share.PublicKey().Bytes()}
	object := must(f.Apple.Apple(authority.App{ID: network.AppID, ClientDataHash: must(m.ClientDataHash()), Category: 4, At: time.Now()}))
	m.Device = &vault.Device{Platform: vault.Simulated, AppID: network.AppID, Attestation: object}
	return m, share
}

// Device enrols one, and gives its node.
func (f *Federation) Device(ctx context.Context, name, person string) (*vault.Node, *ecdh.PrivateKey) {
	ginkgo.GinkgoHelper()
	m, share := f.NewDevice(name, person)
	return f.Node(name, f.Enrol(ctx, m)), share
}
