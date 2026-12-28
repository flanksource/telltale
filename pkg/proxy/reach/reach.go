// Package reach limits which addresses are dialled for a name that somebody else
// chose. A name can lead elsewhere the second time, so this looks at the address
// itself, as it is dialled.
package reach

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"syscall"
	"time"

	commons "github.com/flanksource/commons/http"

	"github.com/flanksource/telltale/pkg/proxy/policy"
)

var (
	// shared is what carriers and Tailscale use, which netip doesn't call private.
	shared = netip.MustParsePrefix("100.64.0.0/10")
	// Addresses of IPv6 that lead to one of IPv4 inside them.
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

// metadata is where clouds give out credentials, in ranges that are else those of
// services: AWS and Google Cloud by IPv6, and Alibaba Cloud.
var metadata = []netip.Prefix{netip.MustParsePrefix("fd00:ec2::/32"), netip.MustParsePrefix("fd20:ce::254/128"), netip.MustParsePrefix("100.100.100.200/32")}

// plain is the address that ip leads to.
func plain(ip netip.Addr) netip.Addr {
	ip = ip.Unmap().WithZone("")
	bytes := ip.As16()
	switch {
	case nat64.Contains(ip):
		return netip.AddrFrom4([4]byte(bytes[12:16]))
	case sixToFour.Contains(ip):
		return netip.AddrFrom4([4]byte(bytes[2:6]))
	}
	return ip
}

func internal(ip netip.Addr) bool { return ip.IsPrivate() || shared.Contains(ip) }

func parse(address string) (netip.Addr, error) {
	at, err := netip.ParseAddrPort(address)
	if err != nil {
		return netip.Addr{}, err
	}
	return plain(at.Addr()), nil
}

// Public checks that an address is one of the internet.
func Public(address string) error {
	ip, err := parse(address)
	if err != nil {
		return err
	}
	if !ip.IsGlobalUnicast() || internal(ip) {
		return fmt.Errorf("%s is not an address of the internet", ip)
	}
	return nil
}

// Dialer connects to hosts of the internet, and to services of a cluster if Cluster.
type Dialer struct {
	// Cluster lets the name of a service lead to an address in the cluster.
	Cluster bool
	// Never are addresses that no service may lead to, such as the API server's.
	Never []netip.Addr
	// dial is for tests, which have no server on the internet.
	dial func(ctx context.Context, network, address string) (net.Conn, error)
}

// service checks what the name of a service led to. Whoever has the service decides
// where that is, but it can't be this machine, its cloud's metadata or the internet.
func (d Dialer) service(address string) error {
	ip, err := parse(address)
	if err != nil {
		return err
	}
	if !ip.IsGlobalUnicast() || !internal(ip) || slices.ContainsFunc(metadata, func(of netip.Prefix) bool { return of.Contains(ip) }) {
		return fmt.Errorf("%s is not the address of a service in the cluster", ip)
	}
	if slices.Contains(d.Never, ip) {
		return fmt.Errorf("%s is the API server of the cluster, which no role may reach", ip)
	}
	return nil
}

// DialContext checks each address that the host leads to.
func (d Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if d.dial != nil {
		return d.dial(ctx, network, address)
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	check := Public
	if policy.IsService(host) {
		if !d.Cluster {
			return nil, fmt.Errorf("%s is a service of a cluster, which cannot be reached from here", host)
		}
		check = d.service
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: func(_, address string, _ syscall.RawConn) error { return check(address) }}
	return dialer.DialContext(ctx, network, address)
}

// TLS is what an upstream has to prove. It can't be left out: commons' client accepts
// any certificate until it is told what to check.
type TLS struct {
	// CA is the PEM certificate of who signed the upstream's, besides the public ones.
	CA string
	// Cert and Key are what the upstream knows this client by, in PEM.
	Cert, Key string
}

// Client is commons' client that reaches what d does. It verifies the certificate of
// every https address, uses no proxy, follows no redirect, and has no limit on an
// answer as a whole, which can be a stream.
func (d Dialer) Client(settings TLS) (*commons.Client, error) {
	if (settings.Cert == "") != (settings.Key == "") {
		return nil, errors.New("a client certificate needs its key, and a key its certificate")
	}
	// Before Use, which would else choose for itself not to verify.
	client, err := commons.NewClient().TLSConfig(commons.TLSConfig{InsecureSkipVerify: false, CA: settings.CA, Cert: settings.Cert, Key: settings.Key, HandshakeTimeout: 10 * time.Second})
	if err != nil {
		return nil, err
	}
	return client.Use(d.over).Timeout(0).RedirectPolicy(0), nil
}

// refused sends nothing.
type refused struct{ error }

func (r refused) RoundTrip(*http.Request) (*http.Response, error) { return nil, r.error }

// Transport is one of Go's own that reaches what d does, for who has no use for
// commons' client. It verifies certificates, and uses no proxy.
func (d Dialer) Transport() *http.Transport {
	return d.over(&http.Transport{TLSHandshakeTimeout: 10 * time.Second}).(*http.Transport)
}

// over is the transport of a client that dials with d. What is around it stays, such as
// the logging that a program put around Go's default one.
func (d Dialer) over(next http.RoundTripper) http.RoundTripper {
	if around, is := next.(commons.TransportWrapper); is {
		return around.Rewrap(d.over(around.Unwrap()))
	}
	own, is := next.(*http.Transport)
	if !is {
		return refused{fmt.Errorf("a %T cannot be told what to reach", next)}
	}
	transport := own.Clone()
	transport.DialContext, transport.DialTLSContext, transport.Proxy = d.DialContext, nil, nil
	transport.ForceAttemptHTTP2, transport.IdleConnTimeout, transport.MaxIdleConnsPerHost = true, 90*time.Second, 16
	return transport
}
