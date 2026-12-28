// Package client uses the secrets of an offline hub from another program. It keeps
// what it gets in memory alone, so that no copy of a secret is left on a disk.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
)

const largestAnswer = 2 << 20

// Hub is an offline hub, as a program on its tailnet reaches it, or one with a token
// of its broker.
type Hub struct {
	address string
	http    *http.Client
	token   func(ctx context.Context, refused string) (string, error)
}

// tailnets are the addresses that Tailscale gives to machines.
var tailnets = []netip.Prefix{netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("fd7a:115c:a1e0::/48")}

// private refuses an address that is not on a tailnet or this machine. Requests have
// no TLS: WireGuard is what protects them.
func private(_, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := to.Addr().Unmap()
	if ip.IsLoopback() || slices.ContainsFunc(tailnets, func(p netip.Prefix) bool { return p.Contains(ip) }) {
		return nil
	}
	return fmt.Errorf("%s is not on a tailnet, so a secret would go there unprotected", ip)
}

// Options are how a program reaches a hub, and what says who the program is.
type Options struct {
	// Address is such as http://telltale-offline on a tailnet, or
	// https://hub.example.com for a hub that takes the tokens of a broker.
	Address string
	// Through is the client of a machine that a program has on the tailnet itself, or
	// one that trusts the certificate of the hub. Without one on a tailnet, it uses the
	// Tailscale of the machine that it runs on.
	Through *http.Client
	// Token is that of the access broker, for a hub at an https address. Refused is
	// one that the hub did not accept, which another has to take the place of.
	Token func(ctx context.Context, refused string) (string, error)
}

// ErrToken is when the hub does not accept the token of the broker, nor a new one.
var ErrToken = errors.New("the hub does not accept the broker's token")

// New is for an offline hub at an address.
func New(options Options) (*Hub, error) {
	parsed, err := url.Parse(options.Address)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || strings.Trim(parsed.Path, "/") != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("an offline hub is at an address such as http://telltale-offline, not %q", options.Address)
	}
	switch {
	case parsed.Scheme == "http" && options.Token != nil:
		return nil, fmt.Errorf("a token must not go over plain HTTP: the hub's address must be https, not %q", options.Address)
	case parsed.Scheme == "https" && options.Token == nil:
		return nil, fmt.Errorf("the hub at %q needs the token of a broker: without one, use its address on the tailnet, such as http://telltale-offline", options.Address)
	}
	h := &Hub{address: parsed.Scheme + "://" + parsed.Host, token: options.Token, http: &http.Client{Timeout: time.Minute}}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if parsed.Scheme == "http" {
		dialer.Control = private
	}
	if options.Through != nil {
		h.http.Transport = options.Through.Transport
	} else {
		// A proxy from the environment would read everything.
		h.http.Transport = &http.Transport{DialContext: dialer.DialContext, IdleConnTimeout: time.Minute, TLSHandshakeTimeout: 10 * time.Second}
	}
	h.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return h, nil
}

// send has the hub answer one request. A token that it does not accept is replaced
// once: it did nothing then, so any action can be asked for again.
func (h *Hub) send(ctx context.Context, action secrets.Action, body []byte) (*http.Response, error) {
	token := ""
	for again := false; ; again = true {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, h.address+secrets.Path+string(action), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set(secrets.Header, secrets.HeaderValue)
		if h.token != nil {
			if token, err = h.token(ctx, token); err != nil {
				return nil, err
			}
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := h.http.Do(request)
		if err != nil {
			return nil, fmt.Errorf("the offline hub: %w", err)
		}
		if response.StatusCode != http.StatusUnauthorized || h.token == nil {
			return response, nil
		}
		_ = response.Body.Close()
		if again {
			return nil, fmt.Errorf("the offline hub: %w", ErrToken)
		}
	}
}

// Do has the hub do one thing, and reads its answer. The error is secrets.ErrRefused
// or secrets.ErrNotFound if the hub says so, or ErrToken.
func (h *Hub) Do(ctx context.Context, action secrets.Action, ask secrets.Ask, into any) error {
	body, err := json.Marshal(ask)
	if err != nil {
		return err
	}
	defer clear(body)
	response, err := h.send(ctx, action, body)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(response.Body, largestAnswer))
	if err != nil {
		return fmt.Errorf("the offline hub: %w", err)
	}
	defer clear(answer)
	subject := strings.TrimSpace(string(action) + " " + ask.Name)
	switch response.StatusCode {
	case http.StatusOK:
		if err := json.Unmarshal(answer, into); err != nil {
			return fmt.Errorf("the offline hub: %s: an answer that cannot be read: %w", subject, err)
		}
		return nil
	case http.StatusForbidden:
		return fmt.Errorf("the offline hub: %s: %w", subject, secrets.ErrRefused)
	case http.StatusNotFound:
		return fmt.Errorf("the offline hub: %s: %w", subject, secrets.ErrNotFound)
	}
	return fmt.Errorf("the offline hub: %s: status %d: %s", subject, response.StatusCode, bytes.TrimSpace(answer))
}

// refresh keeps a call to a hub that is away from being made again each time.
const refresh = time.Minute

var errNothing = errors.New("the offline hub gave nothing")
