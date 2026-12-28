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

// Hub is an offline hub, as a program on its tailnet reaches it.
type Hub struct {
	address string
	http    *http.Client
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

// New is for a hub at an address such as http://telltale-offline. Through is the
// client of a machine that a program has on the tailnet itself. Without one, it uses
// the Tailscale of the machine that it runs on.
func New(address string, through *http.Client) (*Hub, error) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" || parsed.User != nil || strings.Trim(parsed.Path, "/") != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("an offline hub is at an address such as http://telltale-offline, not %q", address)
	}
	h := &Hub{address: "http://" + parsed.Host, http: &http.Client{Timeout: time.Minute}}
	if through != nil {
		h.http.Transport = through.Transport
	} else {
		// A proxy from the environment would read everything.
		h.http.Transport = &http.Transport{DialContext: (&net.Dialer{Timeout: 10 * time.Second, Control: private}).DialContext, IdleConnTimeout: time.Minute}
	}
	h.http.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return h, nil
}

// Do has the hub do one thing, and reads its answer. The error is secrets.ErrRefused
// or secrets.ErrNotFound if the hub says so.
func (h *Hub) Do(ctx context.Context, action secrets.Action, ask secrets.Ask, into any) error {
	body, err := json.Marshal(ask)
	if err != nil {
		return err
	}
	defer clear(body)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, h.address+secrets.Path+string(action), bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(secrets.Header, secrets.HeaderValue)
	response, err := h.http.Do(request)
	if err != nil {
		return fmt.Errorf("the offline hub: %w", err)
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
