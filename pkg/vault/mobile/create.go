package mobile

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/hub/remote"
	"github.com/flanksource/telltale/pkg/vault/hub/wire"
	"github.com/flanksource/telltale/pkg/vault/join"
)

// Claimed is what somebody is about to create, for the app to show.
type Claimed struct {
	Hub          string `json:"hub"`
	Organization string `json:"organization"`
	Environment  string `json:"environment"`
}

// Created is a vault that runs. The page shows the same Mark.
type Created struct {
	Organization string `json:"organization"`
	Environment  string `json:"environment"`
	Genesis      string `json:"genesis"`
	Mark         string `json:"mark"`
	// Cautions are for the app to show from then on.
	Cautions []string `json:"cautions,omitempty"`
}

// creating is a vault that is not finished. It is written before each step, so that a
// step can be repeated.
type creating struct {
	Hub     string       `json:"hub"`
	Claim   wire.Claim   `json:"claim"`
	Claimed wire.Claimed `json:"claimed"`
	// Network is there once the first entry was made. Sent is whether the hub can have
	// it, after which it never changes.
	Network *vault.Network `json:"network,omitempty"`
	Sent    bool           `json:"sent,omitempty"`
}

func (i Identity) creating() string { return filepath.Join(i.Directory, "creating.json") }

func exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// keep writes a file, or leaves it as it was. YAML has what JSON has.
func keep(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// kept reads what keep wrote, or gives nil.
func kept[T any](path string) (*T, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	value := new(T)
	if err := yaml.UnmarshalStrict(data, value); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return value, nil
}

// readCode reads https://<hub>/start#<code>.
func readCode(link string) (hub, ticket string, err error) {
	u, err := url.Parse(link)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "/start" || u.RawQuery != "" || u.Fragment == "" || u.Scheme != "https" && (u.Scheme != "http" || !here(u.Hostname())) {
		return "", "", errors.New("that is not a code to begin a vault")
	}
	return u.Scheme + "://" + u.Host, u.Fragment, nil
}

// here is this computer, for a test in a simulator.
func here(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// claim shows a hub the code, and changes nothing else.
func (i Identity) claim(ctx context.Context, link string) (*Claimed, error) {
	hub, ticket, err := readCode(link)
	if err != nil {
		return nil, err
	}
	if has, err := exists(i.Network); err != nil || has {
		return nil, errors.Join(err, errors.New("this phone has a vault already"))
	}
	if waits, err := exists(i.joining()); err != nil || waits {
		return nil, errors.Join(err, errors.New("this phone waits to administer another vault: stop that first"))
	}
	c, err := kept[creating](i.creating())
	if err != nil {
		return nil, err
	}
	other := c == nil || c.Claim.Ticket != ticket || c.Hub != hub
	if c != nil && c.Sent && other {
		return nil, fmt.Errorf("this phone began %s and did not finish it: try that again, or start over", c.Claimed.Organization)
	}
	if other {
		c = &creating{Hub: hub, Claim: wire.Claim{Ticket: ticket, Claimant: rand.Text()}}
		if err := keep(i.creating(), c); err != nil {
			return nil, err
		}
	}
	claimed, err := remote.Claim(ctx, web, hub, c.Claim)
	if err != nil {
		return nil, err
	}
	if c.Network == nil {
		c.Claimed = *claimed
	}
	return &Claimed{Hub: hub, Organization: c.Claimed.Organization, Environment: string(c.Claimed.Environment)}, keep(i.creating(), c)
}

// create goes from a claimed code to a vault that runs, with this phone and the hub in
// it. Asked again, it goes on where it stopped.
func (i Identity) create(ctx context.Context, device *vault.Member, emulated *vault.Emulated, use Use) (*Created, error) {
	c, err := kept[creating](i.creating())
	if err != nil {
		return nil, err
	}
	if c == nil || c.Claimed.Ledger == "" {
		if done, err := exists(i.Network); err != nil || !done {
			return nil, errors.Join(err, errors.New("scan the code of the page first"))
		}
		network, _, err := i.load()
		if err != nil {
			return nil, err
		}
		return created(network, i.organization())
	}
	if err := i.first(c, device, emulated); err != nil {
		return nil, err
	}
	node, err := i.administrator(c.Network, use)
	if err != nil {
		return nil, err
	}
	// This asks for a face, before the hub hears of anything.
	d, err := client.Enrol(node, *device)
	if err != nil {
		return nil, err
	}
	if err := i.begin(ctx, c, node); err != nil {
		return nil, err
	}
	signed, err := record(ctx, node, *device, d)
	if err != nil {
		return nil, err
	}
	member, err := remote.Hub{URL: c.Hub, HTTP: web, Node: node}.Connect(ctx)
	if err != nil {
		return nil, err
	}
	if d, err = client.Enrol(node, *member); err != nil {
		return nil, err
	}
	if _, err := record(ctx, node, *member, d); err != nil {
		return nil, err
	}
	if err := keep(i.Member, client.Draft{Signed: *signed}); err != nil {
		return nil, err
	}
	// The app takes this one for a vault that is there, so it is the last.
	if err := keep(i.Network, c.Network); err != nil {
		return nil, err
	}
	if _, _, err := i.load(); err != nil {
		return nil, errors.Join(err, os.Remove(i.Network))
	}
	if err := os.Remove(i.creating()); err != nil {
		return nil, err
	}
	return created(c.Network, i.organization())
}

func created(network *vault.Network, organization string) (*Created, error) {
	state, err := vault.NewState(network, nil)
	if err != nil {
		return nil, err
	}
	genesis := network.Find(organization).Ledger.Genesis
	return &Created{Organization: organization, Environment: string(network.Environment()), Genesis: genesis, Mark: join.Mark(genesis), Cautions: state.Administration(organization).Cautions()}, nil
}

// first makes the first entry, once.
func (i Identity) first(c *creating, device *vault.Member, emulated *vault.Emulated) error {
	if device == nil || device.Device == nil || device.ID() != i.Name {
		return errors.New("create needs this phone, as Apple vouched for it")
	}
	organization, name, _ := strings.Cut(i.Administrator, "/")
	if organization != c.Claimed.Organization || device.Organization != organization || device.Name == name || device.Person != name {
		return fmt.Errorf("the code is for %s, and its administrator %s needs another name than the phone %s of %s", c.Claimed.Organization, i.Administrator, i.Name, device.Person)
	}
	if c.Network == nil {
		o, err := client.Begin{Environment: c.Claimed.Environment, Genesis: vault.Genesis{Organization: organization, Need: 1, Admins: []vault.Admin{{Name: name, Key: i.AdminKey}}}, Key: c.Claimed.Key, URL: c.Claimed.URL, Now: time.Now()}.Make()
		if err != nil {
			return err
		}
		network := &vault.Network{Organizations: []vault.Organization{*o}, Apps: []string{device.Device.AppID}, Emulated: emulated}
		// What the ledger would refuse has to come before there is one.
		if err := errors.Join(network.Validate(), network.CheckMember(device, time.Now())); err != nil {
			return err
		}
		c.Network = network
		if err := keep(i.creating(), c); err != nil {
			return err
		}
	}
	state, err := vault.NewState(c.Network, nil)
	if err != nil {
		return err
	}
	if is := state.Administration(organization); !bytes.Equal(is.Admins[0].Key, i.AdminKey) {
		return errors.New("this phone has other keys than when it began the vault: start over")
	}
	return nil
}

// begin has the hub start the ledger, and reads it: it has to begin with this phone's
// entry, and be signed with the key that the code was for.
func (i Identity) begin(ctx context.Context, c *creating, node *vault.Node) error {
	if !c.Sent {
		c.Sent = true
		if err := keep(i.creating(), c); err != nil {
			return err
		}
	}
	refused := remote.Begin(ctx, web, c.Hub, wire.Begin{Claim: c.Claim, Network: *c.Network})
	// The hub forgets a code after a while, though the ledger runs.
	_, err := node.Sync(ctx)
	if err == nil || refused == nil {
		return err
	}
	if said := new(remote.Error); errors.As(refused, &said) && said.Status >= 400 && said.Status < 500 {
		// There is no such vault, so another code can begin one.
		c.Sent = false
		return errors.Join(refused, keep(i.creating(), c))
	}
	return refused
}

// record adds the draft of a member, unless it is there already.
func record(ctx context.Context, node *vault.Node, member vault.Member, d *client.Draft) (*vault.Signed, error) {
	state, err := node.Sync(ctx)
	if err != nil {
		return nil, err
	}
	digest, err := member.Digest()
	if err != nil {
		return nil, err
	}
	if signed := state.Enrolment(digest); signed != nil {
		return signed, nil
	}
	return &d.Signed, d.Record(ctx, node)
}

func (i Identity) organization() string {
	for _, name := range []string{i.Name, i.Administrator} {
		if organization, _, isID := strings.Cut(name, "/"); isID {
			return organization
		}
	}
	return ""
}
