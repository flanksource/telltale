// Package identity verifies who is calling a shared proxy from a workload
// identity token: a JWT the caller's platform issues, such as a Kubernetes
// projected service account token or an OIDC token, checked against the
// issuer's published keys. Telltale issues and stores nothing; a caller's
// platform hands out, rotates and expires its tokens.
package identity

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Config names an issuer a proxy trusts.
type Config struct {
	// Name is how EgressPolicy principals refer to this issuer (provider:
	// <name>); empty names it by its Issuer.
	Name string `json:"name,omitempty" clicky:"title=Name,desc=Name EgressPolicy principals refer to this issuer by; defaults to the issuer"`
	// Issuer is the token's iss, such as
	// https://kubernetes.default.svc.cluster.local.
	Issuer string `json:"issuer" clicky:"title=Issuer,desc=The iss a caller's token must carry"`
	// Audience is an aud the token must carry, such as telltale, so a token
	// minted for another service is refused.
	Audience string `json:"audience" clicky:"title=Audience,desc=An aud the caller's token must carry"`
	// JWKS is the issuer's key set: an https URL, a file, or the set itself as
	// JSON, for an issuer the proxy cannot reach. Empty discovers it from the
	// issuer's /.well-known/openid-configuration.
	JWKS string `json:"jwks,omitempty" clicky:"title=JWKS,desc=URL or file of the issuer's keys or the key set itself as JSON; empty discovers them from the issuer"`
	// Require are claims every token must carry with exactly these values, such
	// as repository_owner_id: anyone can get a token from a public issuer.
	Require map[string]string `json:"require,omitempty" clicky:"title=Required claims,desc=Claims a token must carry with exactly these values, such as repository_owner_id for GitHub Actions"`
}

// Validate is the static check of a config: it reads nothing.
func (c Config) Validate() error {
	var errs []error
	if u, err := url.Parse(c.Issuer); err != nil || u.Scheme != "https" || u.Host == "" {
		errs = append(errs, fmt.Errorf("auth.oidc.issuer %q is not an https URL", c.Issuer))
	}
	if strings.TrimSpace(c.Audience) == "" {
		errs = append(errs, errors.New("auth.oidc.audience is required: a token minted for any service would otherwise be accepted"))
	}
	if strings.HasPrefix(c.JWKS, "http://") {
		errs = append(errs, fmt.Errorf("auth.oidc.jwks %q is not https", c.JWKS))
	}
	for name, value := range c.Require {
		if name == "" || value == "" {
			errs = append(errs, fmt.Errorf("auth.oidc.require: %q needs a claim and its value", name))
		}
	}
	return errors.Join(errs...)
}

// ProviderName is how EgressPolicy principals and records name this issuer.
func (c Config) ProviderName() string {
	if c.Name != "" {
		return c.Name
	}
	return c.Issuer
}

// ValidateConfigs is Validate of each issuer, refusing two by one name.
func ValidateConfigs(configs []Config) error {
	var errs []error
	seen := map[string]bool{}
	for i, c := range configs {
		if err := c.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("auth.oidc[%d]: %w", i, err))
		}
		if name := c.ProviderName(); seen[name] {
			errs = append(errs, fmt.Errorf("auth.oidc[%d]: name %q is used twice", i, name))
		}
		seen[c.ProviderName()] = true
	}
	return errors.Join(errs...)
}

// Caller is a verified caller: the issuer that verified it, by its provider
// name, its subject, every claim of its token, and when the token expires.
type Caller struct {
	Provider  string
	Subject   string
	Claims    jwt.MapClaims
	ExpiresAt time.Time
	// Client is the ID of the app that a person signed in to, which acts for
	// them. It is empty for a workload, which brings a token of its own.
	Client string
	// Key is the thumbprint of the device key that the caller's token is bound
	// to (RFC 9449), or empty when whoever has the token can use it. A server
	// that binds tokens must have a proof from this key with each request.
	Key string
}

// Expired reports whether the caller's token has expired at now.
func (c *Caller) Expired(now time.Time) bool {
	return c != nil && !c.ExpiresAt.IsZero() && !now.Before(c.ExpiresAt)
}

// Registry verifies tokens against every issuer a proxy trusts.
type Registry struct {
	byIssuer map[string][]*Verifier
}

// NewRegistry reads every issuer's keys now, so a wrong issuer fails the
// start rather than every caller. transport is as New's.
func NewRegistry(configs []Config, transport http.RoundTripper) (*Registry, error) {
	if err := ValidateConfigs(configs); err != nil {
		return nil, err
	}
	r := &Registry{byIssuer: map[string][]*Verifier{}}
	for _, c := range configs {
		v, err := New(c, transport)
		if err != nil {
			return nil, fmt.Errorf("auth.oidc %s: %w", c.ProviderName(), err)
		}
		r.byIssuer[c.Issuer] = append(r.byIssuer[c.Issuer], v)
	}
	return r, nil
}

// Verify checks raw against the issuers it claims to be from. The unverified
// iss only picks which keys to check it with, so a token never makes another
// issuer's keys be read again.
func (r *Registry) Verify(raw string) (*Caller, error) {
	verifiers := r.byIssuer[unverifiedIssuer(raw)]
	if len(verifiers) == 0 {
		return nil, errors.New("token issuer is not one auth.oidc trusts")
	}
	var errs []error
	for _, v := range verifiers {
		caller, err := v.Verify(raw)
		if err == nil {
			return caller, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

// Claimed are the configs of the issuer raw says it is from, so that a proxy
// started for one token reads only the keys that could verify it.
func Claimed(configs []Config, raw string) []Config {
	issuer := unverifiedIssuer(raw)
	return slices.DeleteFunc(slices.Clone(configs), func(c Config) bool { return c.Issuer != issuer })
}

func unverifiedIssuer(raw string) string {
	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(raw, claims); err != nil {
		return ""
	}
	iss, _ := claims.GetIssuer()
	return iss
}

// refreshAfter is how long keys are trusted before they are read again;
// minRefresh bounds how often an unknown key id can force a read, and retryAfter how
// often keys are asked for that cannot be read.
const (
	refreshAfter = time.Hour
	minRefresh   = time.Minute
	retryAfter   = 5 * time.Second
	fetchTimeout = 10 * time.Second
	maxJWKS      = 1 << 20
)

// Transport reads issuers' keys over https, trusting roots, or the system's
// authorities when nil.
func Transport(roots *x509.CertPool) http.RoundTripper {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}
}

// ErrKeys is when an issuer's keys cannot be read, which says nothing about a token.
var ErrKeys = errors.New("the issuer's keys cannot be read")

// Keys are the public ones that an issuer signs with, read once somebody needs them.
type Keys struct {
	issuer, jwks string
	client       *http.Client

	mu             sync.Mutex
	keys           map[string]any
	fetched, tried time.Time
	failed         error
}

// NewKeys are those of an issuer, at jwks as in a Config. transport reads them.
func NewKeys(issuer, jwks string, transport http.RoundTripper) *Keys {
	return &Keys{issuer: issuer, jwks: jwks, client: &http.Client{Timeout: fetchTimeout, Transport: transport}}
}

// Verifier checks tokens against one issuer's keys.
type Verifier struct {
	config Config
	keys   *Keys
}

// New reads the issuer's keys now, so a wrong issuer fails the start rather
// than every caller. transport reads them.
func New(config Config, transport http.RoundTripper) (*Verifier, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	v := &Verifier{config: config, keys: NewKeys(config.Issuer, config.JWKS, transport)}
	if err := v.keys.refresh(); err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	return v, nil
}

// Verify checks raw's signature, issuer, audience and lifetime.
func (v *Verifier) Verify(raw string) (*Caller, error) {
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, v.keys.Find,
		jwt.WithIssuer(v.config.Issuer), jwt.WithAudience(v.config.Audience), jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second), jwt.WithValidMethods([]string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512"}))
	if err != nil {
		return nil, err
	}
	subject, _ := claims.GetSubject()
	if subject == "" {
		return nil, errors.New("token has no sub")
	}
	for name, want := range v.config.Require {
		if got, _ := claims[name].(string); got != want {
			return nil, fmt.Errorf("token's %s is %q, not the one this proxy serves", name, got)
		}
	}
	caller := &Caller{Provider: v.config.ProviderName(), Subject: subject, Claims: claims}
	if exp, err := claims.GetExpirationTime(); err == nil && exp != nil {
		caller.ExpiresAt = exp.Time
	}
	return caller, nil
}

// Find is the issuer's key that a token names by kid, reading the keys again when
// they are old or the kid is new to them.
func (k *Keys) Find(token *jwt.Token) (any, error) {
	kid, _ := token.Header["kid"].(string)
	k.mu.Lock()
	defer k.mu.Unlock()
	key, ok := k.lookup(kid)
	if age := time.Since(k.fetched); age > refreshAfter || !ok && age > minRefresh {
		if k.failed == nil || time.Since(k.tried) > retryAfter {
			k.tried, k.failed = time.Now(), k.refreshLocked()
		}
		if k.failed != nil && !ok {
			return nil, fmt.Errorf("%w: %w", ErrKeys, k.failed)
		}
		key, ok = k.lookup(kid)
	}
	if !ok {
		return nil, fmt.Errorf("issuer has no key %q", kid)
	}
	return key, nil
}

// lookup finds a key by kid; a token without one may use a sole key.
func (k *Keys) lookup(kid string) (any, bool) {
	if key, ok := k.keys[kid]; ok {
		return key, true
	}
	if kid == "" && len(k.keys) == 1 {
		for _, key := range k.keys {
			return key, true
		}
	}
	return nil, false
}

func (k *Keys) refresh() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.refreshLocked()
}

func (k *Keys) refreshLocked() error {
	source := k.jwks
	if source == "" {
		var discovery struct {
			JWKSURI string `json:"jwks_uri"`
		}
		if err := k.readJSON(strings.TrimSuffix(k.issuer, "/")+"/.well-known/openid-configuration", &discovery); err != nil {
			return err
		}
		if !strings.HasPrefix(discovery.JWKSURI, "https://") {
			return fmt.Errorf("issuer %s publishes no https jwks_uri", k.issuer)
		}
		source = discovery.JWKSURI
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := k.readJSON(source, &set); err != nil {
		return err
	}
	keys := map[string]any{}
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		if key, err := k.public(); err == nil {
			keys[k.Kid] = key
		}
	}
	if len(keys) == 0 {
		return fmt.Errorf("the key set of %s holds no RSA or EC signing key", k.issuer)
	}
	k.keys, k.fetched = keys, time.Now()
	return nil
}

// readJSON decodes an https URL, a file or JSON itself.
func (k *Keys) readJSON(source string, into any) error {
	var body io.Reader
	if strings.HasPrefix(source, "{") {
		if err := json.Unmarshal([]byte(source), into); err != nil {
			return fmt.Errorf("auth.oidc.jwks: %w", err)
		}
		return nil
	}
	if strings.HasPrefix(source, "https://") {
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
		if err != nil {
			return err
		}
		resp, err := k.client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("%s: %s", source, resp.Status)
		}
		body = resp.Body
	} else {
		file, err := os.Open(source)
		if err != nil {
			return err
		}
		defer file.Close()
		body = file
	}
	if err := json.NewDecoder(io.LimitReader(body, maxJWKS)).Decode(into); err != nil {
		return fmt.Errorf("%s: %w", source, err)
	}
	return nil
}

type jwk struct {
	Kty, Kid, Use, N, E, Crv, X, Y string
}

func (k jwk) public() (any, error) {
	switch k.Kty {
	case "RSA":
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err := errors.Join(err1, err2); err != nil || len(e) == 0 || len(e) > 4 {
			return nil, errors.New("malformed RSA key")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, nil
	case "EC":
		curve := map[string]elliptic.Curve{"P-256": elliptic.P256(), "P-384": elliptic.P384(), "P-521": elliptic.P521()}[k.Crv]
		x, err1 := base64.RawURLEncoding.DecodeString(k.X)
		y, err2 := base64.RawURLEncoding.DecodeString(k.Y)
		if curve == nil || errors.Join(err1, err2) != nil {
			return nil, errors.New("malformed EC key")
		}
		key := &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		if !curve.IsOnCurve(key.X, key.Y) {
			return nil, errors.New("EC key is not on its curve")
		}
		return key, nil
	}
	return nil, fmt.Errorf("unsupported key type %q", k.Kty)
}

// FromProxyAuthorization is the token a Proxy-Authorization header carries:
// the password of Basic credentials, as a client sends the userinfo of
// http://user:token@proxy, or a Bearer token.
func FromProxyAuthorization(header string) (string, bool) {
	scheme, value, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok {
		return "", false
	}
	value = strings.TrimSpace(value)
	switch {
	case strings.EqualFold(scheme, "Bearer"):
		return value, value != ""
	case strings.EqualFold(scheme, "Basic"):
		decoded, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return "", false
		}
		_, password, ok := strings.Cut(string(decoded), ":")
		return password, ok && password != ""
	}
	return "", false
}
