// Package brokered lets an offline hub answer workloads that are not on its tailnet.
// Each brings a token that an access broker gave it for this hub, over TLS.
package brokered

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
)

// Place is an address to listen on, for the tokens of one broker.
type Place struct {
	Listen string `json:"listen"`
	// Certificate and CertificateKey are PEM files. They are read for each connection,
	// so new ones need no restart.
	Certificate    string `json:"certificate"`
	CertificateKey string `json:"certificateKey"`
	// Address is the hub's own, such as https://hub.example.com: the oidc.audience of
	// the broker's roles for it. A token for anything else is refused.
	Address string `json:"address"`
	// Issuer is the address of the broker.
	Issuer string `json:"issuer"`
	// JWKS are the broker's keys, as a file or JSON, for a hub that cannot reach it.
	JWKS string `json:"jwks,omitempty"`
}

func (p *Place) config() identity.Config {
	return identity.Config{Name: secrets.Broker, Issuer: p.Issuer, Audience: p.Address, JWKS: p.JWKS}
}

func (p *Place) Validate() error {
	if p.Listen == "" || p.Certificate == "" || p.CertificateKey == "" {
		return errors.New("broker: it needs an address to listen on, a certificate and a certificateKey: a token must not go over plain HTTP")
	}
	for name, address := range map[string]string{"address": p.Address, "issuer": p.Issuer} {
		if u, err := url.Parse(address); err != nil || u.Scheme != "https" || u.Host == "" || "https://"+u.Host != address {
			return fmt.Errorf("broker: %s must be https and a host alone, such as https://hub.example.com, not %q", name, address)
		}
	}
	if p.Address == p.Issuer {
		return errors.New("broker: address is the hub's own, and issuer the broker's: they cannot be the same")
	}
	if err := p.config().Validate(); err != nil {
		return fmt.Errorf("broker: %w", err)
	}
	return nil
}

func (p *Place) pair(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	pair, err := tls.LoadX509KeyPair(p.Certificate, p.CertificateKey)
	return &pair, err
}

func (p *Place) Open(context.Context) (hub.Door, error) {
	if _, err := p.pair(nil); err != nil {
		return nil, fmt.Errorf("broker: %w", err)
	}
	listener, err := net.Listen("tcp", p.Listen)
	if err != nil {
		return nil, fmt.Errorf("broker: %w", err)
	}
	return &door{
		Listener: tls.NewListener(listener, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: p.pair}),
		tokens:   tokens{config: p.config(), now: time.Now},
	}, nil
}

type door struct {
	net.Listener
	tokens tokens
}

// Caller is the workload whose token a request brings.
func (d *door) Caller(r *http.Request) (*identity.Caller, error) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if len(r.Header.Values("Authorization")) != 1 || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return nil, fmt.Errorf("%w: it brings none", hub.ErrToken)
	}
	return d.tokens.caller(token)
}

// again is how long a broker is left alone whose keys could not be read, so that
// nobody can have the hub ask it for each request.
const again = 5 * time.Second

// tokens checks those of one broker. It reads the broker's keys once it needs them: a
// hub starts without its broker, for those on its tailnet.
type tokens struct {
	config identity.Config
	now    func() time.Time

	mu       sync.Mutex
	verifier *identity.Verifier
	failed   error
	tried    time.Time
}

func (t *tokens) keys() (*identity.Verifier, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.verifier == nil && (t.failed == nil || t.now().Sub(t.tried) >= again) {
		t.verifier, t.failed = identity.New(t.config, identity.Transport(nil))
		t.tried = t.now()
	}
	return t.verifier, t.failed
}

func (t *tokens) caller(token string) (*identity.Caller, error) {
	if len(identity.Claimed([]identity.Config{t.config}, token)) == 0 {
		return nil, fmt.Errorf("%w: it is not of %s", hub.ErrToken, t.config.Issuer)
	}
	verifier, err := t.keys()
	if err != nil {
		return nil, fmt.Errorf("%w: the broker's keys: %w", hub.ErrUnavailable, err)
	}
	verified, err := verifier.Verify(token)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", hub.ErrToken, err)
	}
	// A person's token, or one of the broker's own, is not for a hub even if a role of
	// the broker has the hub as its audience.
	of, ok := issuer.ParseWorkload(verified.Subject)
	if !ok {
		return nil, fmt.Errorf("%w: it is not of a workload", hub.ErrToken)
	}
	return &identity.Caller{Provider: secrets.Broker, Subject: verified.Subject, ExpiresAt: verified.ExpiresAt,
		Claims: jwt.MapClaims{"role": of.Role, "issuer": of.Issuer, "subject": of.Subject}}, nil
}

var _ hub.Place = (*Place)(nil)
