package definition

import (
	"net"
	"slices"
	"strconv"

	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/tracing/httpproxy"
	"github.com/flanksource/telltale/pkg/tracing/pgproxy"
)

// ProxyHTTP is a recording HTTP proxy the command is routed through.
type ProxyHTTP struct {
	Named
	httpproxy.Options
	// policies are the definition's EgressPolicies, which compile sets on a
	// proxy and which authorize the callers of an auth.mode oidc one.
	policies []policy.EgressPolicy
}

func (p *ProxyHTTP) options(Located) (any, any, error) {
	if len(p.Endpoints) > 0 && p.Auth.Mode == httpproxy.AuthOIDC {
		return httpproxy.Params{Options: p.Options, Policies: p.policies}, nil, nil
	}
	return p.Options, nil, nil
}

// exports are the variables the proxy points the command at it with.
func (p *ProxyHTTP) exports() []string { return p.ExportNames() }

func (p *ProxyHTTP) listen() string { return p.Listen }

// ProxyPostgres routes the command's SQL through a recording proxy.
type ProxyPostgres struct {
	Named
	pgproxy.Options
}

// Naming Env limits exports to that variable and the explicitly named exports.
func (p *ProxyPostgres) options(Located) (any, any, error) {
	return p.proxyOptions(), nil, nil
}

func (p *ProxyPostgres) proxyOptions() pgproxy.Options {
	options := p.Options
	if p.Env != "" && !slices.Contains(p.Export, p.Env) {
		options.Export = append(slices.Clone(p.Export), p.Env)
	}
	return options
}

func (p *ProxyPostgres) exports() []string { return p.proxyOptions().ExportNames() }

func (p *ProxyPostgres) listen() string { return p.Listen }

// proxyEntry is a proxy: the address it binds and the variables it exports.
type proxyEntry interface {
	listen() string
	exports() []string
}

// fixedPort is the port listen names, 0 for a free one or none.
func fixedPort(listen string) (int, error) {
	if listen == "" {
		return 0, nil
	}
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(port)
}
