package httpproxy

import (
	"errors"
	"fmt"
	"net"
	"path"
	"strings"

	"github.com/flanksource/commons-db/query"
	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	egresspolicy "github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/transform"
	"github.com/flanksource/telltale/pkg/tracing"
	"github.com/flanksource/telltale/pkg/tracing/target"

	"github.com/flanksource/commons/properties"
)

// Mode is how much of the traffic through the proxy a capture sees.
type Mode string

const (
	// ModeConnect records each CONNECT tunnel by its host, duration and byte
	// counts, its payload left encrypted.
	ModeConnect Mode = "connect"
	// ModeMITM terminates TLS with an ephemeral CA the capture exports for its
	// processes to trust, recording each decrypted exchange in full.
	ModeMITM Mode = "mitm"
)

// JSONSchema offers the modes as a choice to a start form.
func (Mode) JSONSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []any{ModeConnect, ModeMITM}}
}

// defaultBodies is how much of each body a capture keeps unless its params
// say otherwise: bodies are the likeliest place for both a large payload and
// a secret, so the default stays small enough to read.
const defaultBodies = "256KiB"

// maxBodies is the most of a body a capture may keep.
const maxBodies = 4 << 20

// defaultListen is the address a proxy binds when its options name none: a
// free loopback port.
const defaultListen = "127.0.0.1:0"

// Options configure the recording proxy a capture's processes are pointed at.
// Plain (non-TLS) exchanges are recorded in full in either mode.
type Options struct {
	Mode        Mode   `json:"mode,omitempty" clicky:"title=Mode,desc=connect records HTTPS tunnels by host; mitm decrypts and records each exchange" seams:"proxy"`
	DedupWindow string `json:"dedupWindow,omitempty" clicky:"title=Dedup window,format=duration,desc=Store identical exchanges only once within this duration"`
	// Hosts are host globs (path.Match), without a port, limiting what is
	// recorded and, under mitm, what is decrypted; empty records every host.
	Hosts []string `json:"hosts,omitempty" clicky:"title=Hosts,desc=Host globs without a port to record and decrypt; empty records every host"`
	// Paths are URL-path globs (path.Match) limiting which exchanges are
	// recorded; empty records every path. A tunnel has no path to match, so
	// it is recorded on Hosts alone.
	Paths []string `json:"paths,omitempty" clicky:"title=Paths,desc=URL path globs to record; empty records every path"`
	// Bodies caps how much of each body is kept, as a size such as 64KiB or
	// 4MiB, at most 4MiB; 0 keeps none.
	Bodies string `json:"bodies,omitempty" clicky:"title=Bodies,desc=How much of each body to keep such as 64KiB (at most 4MiB; 0 keeps none)"`
	// Redact names headers to blank on top of the built-in credential headers,
	// which are always blanked.
	Redact []string `json:"redact,omitempty" clicky:"title=Redact headers,desc=Headers to blank beside the credential headers that are always blanked"`
	// NoProxy are host:port addresses the processes reach directly, such as a
	// server the host started, beside the proxy itself.
	NoProxy []string `json:"noProxy,omitempty" clicky:"title=No proxy,desc=host:port addresses the command reaches directly" seams:"proxy"`
	// UpstreamCA is a PEM file of authorities the proxy trusts beside the
	// system roots when, under mitm, it connects to the real server, such as a
	// local test server's own certificate. It is read when the capture starts.
	UpstreamCA string `json:"upstreamCA,omitempty" clicky:"title=Upstream CA file,desc=PEM file of authorities the proxy trusts beside the system roots under mitm" seams:"proxy"`
	// CA is a CA certificate and key a mitm proxy signs with on every start,
	// in place of one generated per run, so a long-lived gateway's clients
	// trust it once. Both files are read when the capture starts.
	CA CAFiles `json:"ca,omitzero" clicky:"title=CA,desc=PEM CA certificate and key files to sign with instead of a per-run CA" seams:"proxy"`
	// TLS serves the proxy itself over TLS, with a certificate its CA signs
	// for the name each client dials, so a client's CONNECT and the token in
	// its Proxy-Authorization cross the network encrypted. The proxy is then
	// exported as an https:// URL.
	TLS bool `json:"tls,omitempty" clicky:"title=TLS,desc=Serve the proxy over TLS with a certificate signed by its CA" seams:"proxy"`
	// Auth is how the proxy identifies its callers, once per tunnel, before
	// any endpoint is chosen. passthrough admits whoever reaches its port, so
	// endpoints on a non-loopback listen require another mode.
	Auth Auth `json:"auth,omitzero" clicky:"title=Auth,desc=How the proxy identifies its callers" seams:"proxy"`
	// Listen is the host:port the proxy binds; empty is a free loopback port.
	// A port another process holds fails the start.
	Listen string `json:"listen,omitempty" clicky:"title=Listen,desc=host:port the proxy listens on such as 127.0.0.1:18080; empty takes a free loopback port" seams:"proxy"`
	// Export renames the variables the proxy is exported under, so two
	// proxies in one run each point the command at their own.
	Export Export `json:"export,omitzero" clicky:"title=Export,desc=Variable names the proxy and its CA are exported under" seams:"proxy"`
	// Endpoints route requests to connections, which authenticate them: a
	// client holds only each endpoint's placeholder. They are enforced apart
	// from hosts and paths, which only choose what is recorded.
	Endpoints []endpoint.Policy `json:"endpoints,omitempty" clicky:"title=Endpoints,desc=Routes to connections that authenticate the requests they forward" seams:"proxy"`
	// Transform changes the requests that no endpoint routes, to the hosts that
	// a mitm proxy decrypts, and their responses. Those that an endpoint routes
	// are changed by the EgressPolicies that authorize them.
	Transform *egresspolicy.HTTPTransform `json:"transform,omitempty" clicky:"title=Transform,desc=CEL expressions that change the requests no endpoint routes and their responses" seams:"proxy"`
}

// AuthMode is the scheme a proxy identifies its callers by.
type AuthMode string

const (
	// AuthPassthrough identifies no caller: whoever reaches the port is admitted.
	AuthPassthrough AuthMode = "passthrough"
	// AuthOIDC verifies a workload identity JWT each caller puts in the proxy
	// URL against any of the issuers auth.oidc lists.
	AuthOIDC AuthMode = "oidc"
)

// Auth is how a proxy identifies its callers: Mode the scheme, and the
// field named after it that scheme's settings.
type Auth struct {
	Mode AuthMode `json:"mode,omitempty" clicky:"title=Mode,desc=passthrough (default) or oidc"`
	// OIDC are the issuers whose tokens callers may present under mode oidc.
	OIDC []identity.Config `json:"oidc,omitempty" clicky:"title=OIDC,desc=Issuers whose workload identity tokens callers may present"`
}

func (a Auth) validate() error {
	switch a.Mode {
	case "", AuthPassthrough:
		if len(a.OIDC) > 0 {
			return errors.New("auth.oidc applies only to auth.mode oidc")
		}
		return nil
	case AuthOIDC:
		if len(a.OIDC) == 0 {
			return errors.New("auth.mode oidc needs auth.oidc: the issuers whose tokens callers present")
		}
		return identity.ValidateConfigs(a.OIDC)
	}
	return fmt.Errorf("auth.mode %q is not %s or %s", a.Mode, AuthPassthrough, AuthOIDC)
}

// identifies reports whether the proxy verifies who its callers are.
func (a Auth) identifies() bool { return a.Mode == AuthOIDC }

// CAFiles are the PEM files of a CA a mitm proxy keeps across starts.
type CAFiles struct {
	Cert string `json:"cert,omitempty" clicky:"title=Certificate file,desc=PEM file with the certificate"`
	Key  string `json:"key,omitempty" clicky:"title=Key file,desc=PEM file with the private key"`
}

// Export names the variables a proxy capture exports. An empty name keeps the
// standard ones: HTTP(S)_PROXY in both cases, NO_PROXY in both cases, and,
// under mitm, the TLS trust variables.
type Export struct {
	// Proxy is the one variable the proxy URL is exported under instead of
	// HTTP_PROXY, http_proxy, HTTPS_PROXY and https_proxy.
	Proxy string `json:"proxy,omitempty" clicky:"title=Proxy variable,desc=Variable the proxy URL is exported under instead of HTTP(S)_PROXY"`
	// NoProxy is the one variable the bypass list is exported under instead
	// of NO_PROXY and no_proxy. With Proxy renamed and NoProxy empty no bypass
	// list is exported: a client reads it only beside the standard proxy names.
	NoProxy string `json:"noProxy,omitempty" clicky:"title=No-proxy variable,desc=Variable the bypass list is exported under instead of NO_PROXY"`
	// CA is the one variable a mitm capture's CA file is exported under
	// instead of the TLS trust variables.
	CA string `json:"ca,omitempty" clicky:"title=CA variable,desc=Variable the mitm CA file is exported under instead of SSL_CERT_FILE and the other trust variables"`
}

// Validate is the static check of a proxy's options: it binds no port and
// reads no file.
func (p Options) Validate() error {
	if p.Mode != ModeConnect && p.Mode != ModeMITM {
		return fmt.Errorf("mode %q is neither %q nor %q", p.Mode, ModeConnect, ModeMITM)
	}
	if _, err := p.bodyLimit(); err != nil {
		return err
	}
	if p.UpstreamCA != "" && strings.TrimSpace(p.UpstreamCA) == "" {
		return errors.New("upstreamCA must not be blank")
	}
	if p.UpstreamCA != "" && p.Mode != ModeMITM {
		return fmt.Errorf("upstreamCA applies only to mode %q: a %q tunnel is verified by its client", ModeMITM, p.Mode)
	}
	if (p.CA.Cert != "" && strings.TrimSpace(p.CA.Cert) == "") || (p.CA.Key != "" && strings.TrimSpace(p.CA.Key) == "") {
		return errors.New("ca cert and key must not be blank")
	}
	if p.CA != (CAFiles{}) && p.Mode != ModeMITM {
		return fmt.Errorf("ca applies only to mode %q: a %q proxy decrypts nothing", ModeMITM, p.Mode)
	}
	if p.TLS && p.Mode != ModeMITM {
		return fmt.Errorf("tls applies only to mode %q: its CA signs the proxy's certificate", ModeMITM)
	}
	if (p.CA.Cert == "") != (p.CA.Key == "") {
		return errors.New("ca needs both cert and key")
	}
	if p.Export.CA != "" && p.Mode != ModeMITM {
		return fmt.Errorf("export.ca applies only to mode %q: a %q proxy has no CA to export", ModeMITM, p.Mode)
	}
	if len(p.Endpoints) > 0 && p.Mode != ModeMITM {
		return fmt.Errorf("endpoints apply only to mode %q: a %q tunnel cannot be inspected", ModeMITM, p.Mode)
	}
	var endpoints []error
	for _, policy := range p.Endpoints {
		endpoints = append(endpoints, egress.ValidateEndpoint(policy))
	}
	if len(p.Endpoints) > 0 && !p.Auth.identifies() && !loopback(p.Listen) {
		endpoints = append(endpoints, fmt.Errorf("listen %s is reachable beyond this host: endpoints there need auth.mode oidc, or anyone who reaches the port uses their credentials", p.Listen))
	}
	endpoints = append(endpoints, p.Auth.validate())
	endpoints = append(endpoints, endpoint.ValidatePlaceholders(p.Endpoints))
	return errors.Join(globs("hosts", p.Hosts), globs("paths", p.Paths), names("redact", p.Redact), names("noProxy", p.NoProxy),
		tracing.ValidateListen(p.Listen), p.Export.validate(), p.validateTransform(), errors.Join(endpoints...))
}

// loopback reports whether a listen address binds only this host; empty is
// the loopback default.
func loopback(listen string) bool {
	if listen == "" {
		return true
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// listenAddress is the address the proxy binds.
func (p Options) listenAddress() string {
	if p.Listen == "" {
		return defaultListen
	}
	return p.Listen
}

// configured reports whether any proxy-only option is set, which only the
// proxy seam honours.
func (p Options) configured() bool {
	return p.Listen != "" || p.TLS || p.Export != Export{} || p.CA != CAFiles{} || p.Auth.Mode != "" || len(p.Auth.OIDC) > 0 || len(p.Endpoints) > 0 || p.Transform != nil
}

func (e Export) validate() error {
	var errs []error
	for _, name := range []struct{ field, value string }{{"export.proxy", e.Proxy}, {"export.noProxy", e.NoProxy}, {"export.ca", e.CA}} {
		if name.value == "" {
			continue
		}
		if err := query.ValidateEnvName(name.value); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name.field, err))
		}
	}
	return errors.Join(errs...)
}

// Params are a capture's Options on the seam it is armed through, and the
// EgressPolicies that authorize callers on its endpoints.
type Params struct {
	Options
	Policies []egresspolicy.EgressPolicy `json:"policies,omitempty" clicky:"title=Egress policies,desc=EgressPolicy resources that say which callers may do what through the endpoints" seams:"proxy"`
	Target   target.Target               `json:"target,omitzero"`
}

// validatePolicies is the static check of each EgressPolicy, which only a
// mitm proxy that verifies its callers with auth.mode oidc enforces.
func (p Params) validatePolicies() error {
	var errs []error
	if len(p.Policies) > 0 && (p.Mode != ModeMITM || !p.Auth.identifies()) {
		errs = append(errs, fmt.Errorf("policies apply only to mode %q with auth.mode %q: they authorize the callers it verifies", ModeMITM, AuthOIDC))
	}
	for _, pol := range p.Policies {
		if err := check(&pol); err != nil {
			errs = append(errs, fmt.Errorf("egress policy %s: %w", pol.Name, err))
		}
	}
	return errors.Join(errs...)
}

func check(pol *egresspolicy.EgressPolicy) error {
	if err := pol.Validate(); err != nil {
		return err
	}
	return errors.Join(egress.CheckPolicy(pol), pol.CheckTransform(transform.Check))
}

// bodyLimit is how many bytes of each body the capture keeps.
func (p Options) bodyLimit() (int64, error) {
	limit, err := properties.ParseBytes(p.Bodies)
	if err != nil {
		return 0, fmt.Errorf("bodies: %w", err)
	}
	if limit < 0 || limit > maxBodies {
		return 0, fmt.Errorf("bodies %q is not between 0 and 4MiB", p.Bodies)
	}
	return limit, nil
}

func globs(field string, patterns []string) error {
	for _, pattern := range patterns {
		if _, err := path.Match(pattern, ""); err != nil || strings.TrimSpace(pattern) == "" {
			return fmt.Errorf("%s: %q is not a glob", field, pattern)
		}
	}
	return nil
}

func names(field string, values []string) error {
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("%s: a name must not be blank", field)
		}
	}
	return nil
}
