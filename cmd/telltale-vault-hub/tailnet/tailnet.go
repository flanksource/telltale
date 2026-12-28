// Package tailnet makes a hub a machine of its own on a Tailscale network, which
// needs nothing from the machine that it runs on.
package tailnet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"tailscale.com/client/local"
	"tailscale.com/client/tailscale/apitype"
	"tailscale.com/envknob"
	"tailscale.com/tsnet"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub"
)

// Place is a machine on a tailnet.
type Place struct {
	Hostname string `json:"hostname"`
	// Tags are what the hub is on the tailnet, such as tag:telltale-hub.
	Tags []string `json:"tags,omitempty"`
	// Directory keeps the hub's key on the tailnet.
	Directory string `json:"directory"`
	// AuthKey is a file with a key that lets the hub join, for its first start.
	AuthKey string `json:"authKey,omitempty"`
	// Control is another control server than Tailscale's.
	Control string `json:"control,omitempty"`
}

// joining is how long a hub waits to be let into its tailnet.
const joining = 2 * time.Minute

func (p *Place) Validate() error {
	if p.Hostname == "" || p.Directory == "" {
		return errors.New("tailnet: it needs a hostname and a directory")
	}
	for _, tag := range p.Tags {
		if !strings.HasPrefix(tag, "tag:") {
			return fmt.Errorf("tailnet: %q is no tag, such as tag:hub", tag)
		}
	}
	return nil
}

type door struct {
	net.Listener
	address net.Addr
	server  *tsnet.Server
	local   *local.Client
}

// Addr is where others on the tailnet find it: the listener says only its port.
func (d *door) Addr() net.Addr { return d.address }

// HTTP is for requests that this hub makes to others on the tailnet.
func (d *door) HTTP() *http.Client { return d.server.HTTPClient() }

func (d *door) Close() error { return errors.Join(d.Listener.Close(), d.server.Close()) }

func (d *door) Caller(r *http.Request) (*identity.Caller, error) {
	who, err := d.local.WhoIs(r.Context(), r.RemoteAddr)
	if err != nil {
		return nil, err
	}
	return callerOf(who), nil
}

// callerOf is a person by their login, or a machine with tags by its name: such a
// machine belongs to nobody. Its tags are the groups that it is in, for rules.
func callerOf(who *apitype.WhoIsResponse) *identity.Caller {
	node := strings.TrimSuffix(who.Node.Name, ".")
	if who.Node.IsTagged() {
		tags := make([]any, len(who.Node.Tags))
		for i, tag := range who.Node.Tags {
			tags[i] = tag
		}
		return &identity.Caller{Provider: "tailnet", Subject: node, Claims: jwt.MapClaims{"node": node, "groups": tags}}
	}
	login := who.UserProfile.LoginName
	return &identity.Caller{Provider: "tailnet", Subject: login, Claims: jwt.MapClaims{"node": node, "login": login, "groups": []any{}}}
}

func (p *Place) Open(ctx context.Context) (_ hub.Door, err error) {
	// It would send its logs to Tailscale otherwise.
	envknob.SetNoLogsNoSupport()
	server := &tsnet.Server{Hostname: p.Hostname, Dir: p.Directory, ControlURL: p.Control, AdvertiseTags: p.Tags, Logf: func(string, ...any) {}}
	if p.AuthKey != "" {
		key, err := os.ReadFile(p.AuthKey)
		if err != nil {
			return nil, fmt.Errorf("tailnet: %w", err)
		}
		server.AuthKey = strings.TrimSpace(string(key))
	}
	if err := os.MkdirAll(p.Directory, 0o700); err != nil {
		return nil, fmt.Errorf("tailnet: %w", err)
	}
	waiting, cancel := context.WithTimeout(ctx, joining)
	defer cancel()
	status, err := server.Up(waiting)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("tailnet: join as %s: %w", p.Hostname, err), server.Close())
	}
	client, err := server.LocalClient()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("tailnet: %w", err), server.Close())
	}
	// Without TLS: WireGuard encrypts it, and proves who calls.
	listener, err := server.Listen("tcp", ":80")
	if err != nil {
		return nil, errors.Join(fmt.Errorf("tailnet: %w", err), server.Close())
	}
	return &door{Listener: listener, address: net.TCPAddrFromAddrPort(netip.AddrPortFrom(status.TailscaleIPs[0], 80)), server: server, local: client}, nil
}
