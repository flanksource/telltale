// Package connections finds the commons-db connections that egress endpoints
// name, and authenticates to them.
package connections

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/flanksource/commons-db/connection"
	"github.com/flanksource/commons-db/git"
	"github.com/flanksource/commons-db/models"

	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
)

// Connect finds connections in ctx.
func Connect(ctx connection.ConnectionContext) egress.Connect {
	return func(policy endpoint.Policy) (egress.Upstream, error) {
		conn, err := ctx.HydrateConnectionByURL(policy.Connection)
		if err != nil {
			return egress.Upstream{}, fmt.Errorf("connection %s: %w", policy.Connection, err)
		}
		if conn == nil {
			return egress.Upstream{}, fmt.Errorf("connection %s not found", policy.Connection)
		}
		return egress.Upstream{Type: conn.Type, URL: conn.URL, Transport: func() (http.RoundTripper, error) {
			return newAuthTransport(ctx, *conn, policy.Scope)
		}}, nil
	}
}

// newAuthTransport builds the transport an authenticated request goes upstream
// through: an http connection's own commons-db client, or, for types
// commons-db has no client for yet, one that sets the credential header. A
// GitHub App connection sets a short-lived installation token limited to
// scope, minting one now so bad App credentials or scope fail the start.
func newAuthTransport(ctx connection.ConnectionContext, conn models.Connection, scope *endpoint.Scope) (http.RoundTripper, error) {
	header, scheme := egress.Credential(conn.Type)
	if conn.Type == models.ConnectionTypeGithub && conn.Properties["authType"] == "github-app" {
		var appScope git.GitHubAppTokenScope
		if scope != nil {
			appScope = git.GitHubAppTokenScope{Repositories: scope.Repositories, Permissions: scope.Permissions}
		}
		token, err := git.GitHubAppTokenSource(conn, appScope)
		if err != nil {
			return nil, err
		}
		if _, err := token(ctx); err != nil {
			return nil, err
		}
		base := baseTransport(conn)
		return roundTripper(func(r *http.Request) (*http.Response, error) {
			value, err := token(r.Context())
			if err != nil {
				return nil, err
			}
			r.Header.Set(header, scheme+" "+value)
			return base.RoundTrip(r)
		}), nil
	}
	if scope != nil {
		return nil, errors.New("scope needs a connection that mints scoped credentials: a github connection with properties.authType github-app")
	}
	if conn.Type == models.ConnectionTypeHTTP {
		client, err := connection.NewHTTPConnection(ctx, conn)
		if err != nil {
			return nil, err
		}
		return client.Transport(), nil
	}
	if conn.Password == "" {
		return nil, errors.New("has no credential")
	}
	value := strings.TrimSpace(scheme + " " + conn.Password)
	base := baseTransport(conn)
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		r.Header.Set(header, value)
		return base.RoundTrip(r)
	}), nil
}

// baseTransport is the transport a credential header is set on, verifying
// the upstream's certificate unless the connection says insecureTLS, as
// commons-db's own clients for it do.
func baseTransport(conn models.Connection) *http.Transport {
	transport := &http.Transport{TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 60 * time.Second}
	if conn.InsecureTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return transport
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
