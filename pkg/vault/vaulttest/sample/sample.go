// Package sample runs two organizations that share a secret, inside one program
// and without any cloud. Its vaults and observers say what real ones would, so
// that a device can check and approve requests. It panics when it can't.
package sample

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/holder"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/vaulttest/authority"
)

const (
	// Phone is the member that the caller plays.
	Phone = "acme/alice-iphone"
	// AppID is that of the app on every other device.
	AppID = "TEAM.com.example.vault"

	secret   = "github-app-key"
	content  = "the secret of the sample"
	executor = "acme/acme-aws-1"
	instance = "i-0123456789abcdef0"
)

var organizations = []string{"acme", "partner"}

func must[T any](value T, err error) T {
	check(err)
	return value
}

func check(err error) {
	if err != nil {
		panic(fmt.Errorf("sample network: %w", err))
	}
}

type party struct {
	node   *vault.Node
	sign   *ecdsa.PrivateKey
	share  *ecdh.PrivateKey
	member vault.Member
}

// Network is the two organizations.
type Network struct {
	*vault.Network

	directory string
	apple     *authority.Authority
	nitro     *authority.Authority
	parties   map[string]*party
	servers   []*httptest.Server
	document  *policy.VaultPolicy

	mu sync.Mutex
	// offers are the executor's keys, by offer.
	offers map[string]*ecdh.PrivateKey
	opened []string
}

// Start runs the ledgers, with an administrator for each organization.
func Start(ctx context.Context, directory string) *Network {
	n := &Network{directory: directory, apple: must(authority.New("apple")), nitro: must(authority.New("nitro")), parties: map[string]*party{}, offers: map[string]*ecdh.PrivateKey{}}
	seeds, ledgers := map[string][]byte{}, map[string]*httptest.Server{}
	for _, name := range organizations {
		seeds[name], ledgers[name] = ledger.NewSeed(), httptest.NewUnstartedServer(nil)
	}
	apple := string(n.apple.PEM())
	n.Network = &vault.Network{Apps: []string{AppID}, Emulated: &vault.Emulated{Nitro: string(n.nitro.PEM()), Apple: apple, Web: apple}}
	for _, name := range organizations {
		key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
		n.parties[name+"/admin"] = &party{sign: key}
		genesis := vault.Genesis{Organization: name, Need: 1, Admins: []vault.Admin{{Name: "admin", Key: must(vault.Point(key.Public()))}}}
		n.Organizations = append(n.Organizations, *must(client.Begin{Environment: ledger.Test, Genesis: genesis, Seed: seeds[name], URL: "http://" + ledgers[name].Listener.Addr().String(), Now: time.Now()}.Make()))
	}
	for i, name := range organizations {
		o := n.Organizations[i]
		var keeper *vault.Keeper
		log := must(ledger.OpenLog(ledger.Options{Environment: ledger.Test, Organization: name, Directory: filepath.Join(directory, "ledger-"+name), Seed: seeds[name], Refresh: time.Second, Witnesses: func(entries []ledger.Entry) map[string]ledger.Asked { return keeper.Witnesses(entries) }}))
		keeper = must(vault.NewKeeper(vault.KeeperOptions{Network: n.Network, Log: log, Organization: name, Seed: seeds[name], Directory: filepath.Join(directory, "keeper-"+name)}))
		must(log.Append(ctx, o.First))
		ledgers[name].Config.Handler = ledger.Handler{Log: log, Admit: keeper.Admit, Reader: keeper.Reader}
		ledgers[name].Start()
		n.servers = append(n.servers, ledgers[name])
	}
	for _, name := range organizations {
		n.join(name+"/admin", nil)
	}
	return n
}

// Close stops the servers.
func (n *Network) Close() {
	for _, server := range n.servers {
		server.Close()
	}
}

func (n *Network) serve(handler http.Handler) string {
	server := httptest.NewServer(handler)
	n.servers = append(n.servers, server)
	return server.URL
}

func (n *Network) join(name string, member *vault.Signed) {
	p := n.parties[name]
	p.node = must(vault.NewNode(vault.NodeOptions{Network: n.Network, Signer: vault.Signer{Name: name, Key: p.sign}, Member: member, Directory: filepath.Join(n.directory, "copies", name)}))
}

// Enrol has an administrator enrol a member, and records it. A device without an
// attestation gets one as a simulated device.
func (n *Network) Enrol(ctx context.Context, member vault.Member) *client.Draft {
	if member.Role == vault.RoleDevice && (member.Device == nil || len(member.Device.Attestation) == 0) {
		member.Device = &vault.Device{Platform: vault.Simulated, AppID: AppID, Attestation: must(n.apple.Apple(authority.App{ID: AppID, ClientDataHash: must(member.ClientDataHash()), Category: 3, At: time.Now()}))}
	}
	admin := n.parties[member.Organization+"/admin"].node
	draft := must(client.Enrol(admin, member))
	check(draft.Record(ctx, admin))
	return draft
}

func (n *Network) add(ctx context.Context, id string, role vault.Role, person, address string) {
	organization, name, _ := strings.Cut(id, "/")
	p := &party{sign: must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))}
	p.member = vault.Member{Organization: organization, Name: name, Role: role, Person: person, SignKey: must(vault.Point(p.sign.Public()))}
	if role == vault.RoleDevice || role == vault.RoleVault {
		p.share = must(ecdh.P256().GenerateKey(rand.Reader))
		p.member.ShareKey = p.share.PublicKey().Bytes()
	}
	if role == vault.RoleVault {
		arn := func(service, rest string) string { return "arn:aws:" + service + ":eu-west-1:111111111111:" + rest }
		p.member.URL = address
		p.member.AWS = &vault.AWS{Account: "111111111111", Region: "eu-west-1", Issuer: "https://issuer.example", Role: arn("iam", "role/"+name), ObserverRole: arn("iam", "role/observer"), Key: arn("kms", "key/"+name), Trail: arn("cloudtrail", "trail/"+name), Bucket: name, Canaries: []string{arn("secretsmanager", "secret:canary")}, Probe: arn("secretsmanager", "secret:probe")}
	}
	n.parties[id] = p
	n.join(id, &n.Enrol(ctx, p.member).Signed)
}

// Protect enrols everybody but Phone, which has to be there already, and puts a
// secret under the policy.
func (n *Network) Protect(ctx context.Context, document []byte) {
	address := n.serve(http.HandlerFunc(n.takeShare))
	for id, person := range map[string]string{"acme/alice-mac": "alice", "acme/bob-iphone": "bob", "partner/carol-iphone": "carol", "partner/dan-mac": "dan"} {
		n.add(ctx, id, vault.RoleDevice, person, "")
	}
	for _, id := range []string{executor, "acme/acme-aws-2", "partner/partner-aws"} {
		n.add(ctx, id, vault.RoleVault, "", address)
	}
	for _, id := range []string{"acme/watcher", "partner/watcher"} {
		n.add(ctx, id, vault.RoleObserver, "", "")
	}
	n.add(ctx, "acme/deploy-job", vault.RoleRequester, "", "")
	n.document = must(policy.Decode(document))
	n.document.Spec.Witnesses = nil // its vaults are none, and could not witness
	admin := n.parties["acme/admin"].node
	draft := must(client.Apply(ctx, admin, n.document))
	check(draft.Signed.Sign(n.parties["partner/admin"].node.Signer))
	check(draft.Record(ctx, admin))
	check(must(client.Put(ctx, admin, secret, []byte(content))).Record(ctx, admin))
}

// Request asks for a token for a repository. The executor offers to do it from a
// machine whose release the policy accepts, or from another.
func (n *Network) Request(ctx context.Context, repository string, accepted bool) string {
	asked := must(client.Ask(ctx, n.parties["acme/deploy-job"].node, client.Wish{Secret: secret, Operation: "github-token", Input: map[string]any{"repository": repository}, Reason: "deploy v1.4.0", Executor: executor}))
	registers := map[string]string{}
	for index, value := range n.document.Spec.Trust[0].Measurements[0].PCRs {
		registers[index] = value
	}
	if !accepted {
		registers["4"] = strings.Repeat("b5", 48)
	}
	p, key := n.parties[executor], must(ecdh.P256().GenerateKey(rand.Reader))
	document := must(n.nitro.Nitro(attest.Document{ModuleID: instance + "-tpm0123456789abcdef", At: time.Now(), PCRs: registers, UserData: vault.OfferData(asked.ID, key.PublicKey().Bytes(), p.member.SignKey)}))
	offer := must(p.node.State(ctx, vault.KindOffer, organizations, vault.Offer{Request: asked.ID, Key: key.PublicKey().Bytes(), Document: document}))
	n.mu.Lock()
	defer n.mu.Unlock()
	n.offers[offer.ID()] = key
	return asked.ID
}

// Observe has both observers say that the executor passed every check.
func (n *Network) Observe(ctx context.Context) {
	passed := map[string]string{}
	for _, name := range policy.Checks {
		passed[name] = ""
	}
	for _, observer := range []string{"acme/watcher", "partner/watcher"} {
		node := n.parties[observer].node
		state := must(node.Sync(ctx))
		must(node.State(ctx, vault.KindObservation, organizations, vault.Observation{Vault: executor, Member: state.Members[executor].Digest, Policy: must(n.document.Digest()), Trust: n.document.Spec.Trust[0].Name, Checks: passed, Instance: instance, Covers: time.Now(), Heads: must(node.Heads())}))
	}
}

// State is what the ledgers say now.
func (n *Network) State(ctx context.Context) *vault.State {
	return must(n.parties["acme/admin"].node.Sync(ctx))
}

// Opened are the holders whose share was needed to open the secret, and did.
func (n *Network) Opened() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string{}, n.opened...)
}

// takeShare opens the secret with a share that was sent, and those of the other
// groups. Without it the secret has to stay closed.
func (n *Network) takeShare(out http.ResponseWriter, r *http.Request) {
	var given holder.Share
	if err := json.NewDecoder(r.Body).Decode(&given); err != nil {
		http.Error(out, err.Error(), http.StatusBadRequest)
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	key := n.offers[given.Offer]
	if key == nil {
		http.Error(out, "nobody made that offer", http.StatusNotFound)
		return
	}
	state, err := n.parties["acme/admin"].node.Sync(r.Context())
	if err != nil {
		http.Error(out, err.Error(), http.StatusBadGateway)
		return
	}
	sealed, others := state.Envelopes[secret].Body, []envelope.Released{}
	for _, id := range []string{"partner/carol-iphone", executor, "partner/partner-aws"} {
		_, name, _ := strings.Cut(id, "/")
		released, err := sealed.Release(name, n.parties[id].share, key.PublicKey().Bytes(), []byte(given.Offer))
		if err != nil {
			http.Error(out, err.Error(), http.StatusInternalServerError)
			return
		}
		others = append(others, *released)
	}
	if _, err := sealed.Open(key, []byte(given.Offer), others); err == nil {
		http.Error(out, "the secret opens without that share", http.StatusInternalServerError)
		return
	}
	opened, err := sealed.Open(key, []byte(given.Offer), append(others, given.Released))
	if err != nil || string(opened) != content {
		http.Error(out, fmt.Sprintf("that share does not open the secret: %v", err), http.StatusBadRequest)
		return
	}
	n.opened = append(n.opened, given.Released.Holder)
	out.WriteHeader(http.StatusNoContent)
}

// Agree has another holder give a share for the first offer.
func (n *Network) Agree(ctx context.Context, id, request string) {
	node := n.parties[id].node
	c := must(client.Find(ctx, node, request))
	must(c.Give(ctx, node, n.parties[id].share, c.Offers()[0]))
}
