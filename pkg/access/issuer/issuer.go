// Package issuer signs who holds a grant, as an OpenID Connect issuer that AWS,
// Google Cloud, Azure and Kubernetes can trust. It holds no key of theirs.
//
// It decides nothing: whoever calls Sign must have asked the broker first.
package issuer

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

const (
	// ConfigurationPath and KeysPath are where whoever trusts the issuer finds
	// its keys.
	ConfigurationPath = "/.well-known/openid-configuration"
	KeysPath          = "/.well-known/jwks.json"

	// MaxLifetime is the longest that a token can last.
	MaxLifetime = time.Hour

	// Azure takes no other algorithm.
	algorithm = "RS256"
	minBits   = 2048
)

// Options are what an issuer is made of.
type Options struct {
	// Address is its own, such as https://access.example.com, and the iss of its
	// tokens. Changing it breaks every trust in it.
	Address string
	// Keys are published, and the first of them signs. To change it, add the new
	// key as the second, wait until everybody has read it, and then swap them.
	Keys []*rsa.PrivateKey
	// TokenEndpoint is where the tokens of others can be exchanged by GrantTypes, for
	// clients that find out by the issuer's address alone.
	TokenEndpoint string
	GrantTypes    []string
	// Now is time.Now, but for tests.
	Now func() time.Time
}

// Issuer signs tokens, and serves the documents that they are checked with.
type Issuer struct {
	Options
	id                  string
	configuration, keys []byte
}

type published struct {
	Type      string `json:"kty"`
	ID        string `json:"kid"`
	Use       string `json:"use"`
	Algorithm string `json:"alg"`
	Modulus   string `json:"n"`
	Exponent  string `json:"e"`
}

// New is an issuer at one address.
func New(options Options) (*Issuer, error) {
	if u, err := url.Parse(options.Address); err != nil || u.Scheme != "https" || u.Host == "" || "https://"+u.Host != options.Address {
		return nil, fmt.Errorf("the address of an issuer must be https and a host alone, not %q", options.Address)
	}
	if len(options.Keys) == 0 {
		return nil, errors.New("an issuer needs a key")
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	set, seen := make([]published, len(options.Keys)), map[string]bool{}
	for i, key := range options.Keys {
		if err := check(key); err != nil {
			return nil, fmt.Errorf("key %d of the issuer: %w", i+1, err)
		}
		set[i] = publish(&key.PublicKey)
		if seen[set[i].ID] {
			return nil, fmt.Errorf("key %d of the issuer is there twice", i+1)
		}
		seen[set[i].ID] = true
	}
	keys, err := json.Marshal(map[string]any{"keys": set})
	if err != nil {
		return nil, err
	}
	described := map[string]any{
		"issuer": options.Address, "jwks_uri": options.Address + KeysPath, "response_types_supported": []string{"id_token"},
		"subject_types_supported": []string{"public"}, "id_token_signing_alg_values_supported": []string{algorithm},
	}
	if options.TokenEndpoint != "" {
		described["token_endpoint"], described["grant_types_supported"] = options.TokenEndpoint, options.GrantTypes
	}
	configuration, err := json.Marshal(described)
	if err != nil {
		return nil, err
	}
	return &Issuer{Options: options, id: set[0].ID, keys: keys, configuration: configuration}, nil
}

func check(key *rsa.PrivateKey) error {
	if key == nil || key.N == nil || key.N.BitLen() < minBits {
		return fmt.Errorf("it must be RSA, of at least %d bits", minBits)
	}
	return key.Validate()
}

func publish(key *rsa.PublicKey) published {
	n, e := base64.RawURLEncoding.EncodeToString(key.N.Bytes()), base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())
	// Its thumbprint (RFC 7638), so that a key always has the same ID.
	sum := sha256.Sum256([]byte(`{"e":"` + e + `","kty":"RSA","n":"` + n + `"}`))
	return published{Type: "RSA", ID: base64.RawURLEncoding.EncodeToString(sum[:]), Use: "sig", Algorithm: algorithm, Modulus: n, Exponent: e}
}

// ParseKey reads an RSA key in PKCS #8, as openssl genpkey writes it. Its errors
// hold nothing of the text.
func ParseKey(text string) (*rsa.PrivateKey, error) {
	block, rest := pem.Decode([]byte(strings.TrimSpace(text)))
	if block == nil || block.Type != "PRIVATE KEY" || strings.TrimSpace(string(rest)) != "" {
		return nil, errors.New("the key of the issuer must be one PEM block, PRIVATE KEY")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the key of the issuer is not PKCS #8")
	}
	key, _ := parsed.(*rsa.PrivateKey)
	if err := check(key); err != nil {
		return nil, fmt.Errorf("the key of the issuer: %w", err)
	}
	return key, nil
}

// Audiences that one type of target owns, which limits what a token for them opens.
const (
	AudienceAWS = "sts.amazonaws.com"
	// AudienceOwn is how those of telltale's own start, such as that of a cluster.
	AudienceOwn = "telltale:"
)

// Owned reports whether no other type of target may have tokens for an audience.
func Owned(audience string) bool {
	return audience == AudienceAWS || strings.HasPrefix(audience, AudienceOwn)
}

// Token is what to sign. Until must be no later than that of the broker's Lease.
type Token struct {
	Subject  string
	Audience string
	Groups   []string
	Until    time.Time
	// Claims are more of them, which cannot take the place of those above.
	Claims map[string]any
}

// Sign makes a token for one audience.
func (i *Issuer) Sign(t Token) (string, error) {
	now := i.Now()
	switch {
	case t.Subject == "" || t.Audience == "":
		return "", errors.New("a token needs a subject and an audience")
	case !t.Until.After(now):
		return "", errors.New("a token cannot be for what is over")
	case t.Until.Sub(now) > MaxLifetime:
		return "", fmt.Errorf("a token lasts at most %s", MaxLifetime)
	}
	claims := jwt.MapClaims{}
	maps.Copy(claims, t.Claims)
	maps.Copy(claims, jwt.MapClaims{"iss": i.Address, "sub": t.Subject, "aud": t.Audience, "iat": now.Unix(), "nbf": now.Unix(), "exp": t.Until.Unix(), "jti": rand.Text()})
	if len(t.Groups) > 0 {
		claims["groups"] = t.Groups
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = i.id
	return token.SignedString(i.Keys[0])
}

// Handles reports whether a path is the issuer's.
func Handles(path string) bool { return path == ConfigurationPath || path == KeysPath }

func (i *Issuer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !Handles(r.URL.Path) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "use GET", http.StatusMethodNotAllowed)
		return
	}
	document := i.configuration
	if r.URL.Path == KeysPath {
		document = i.keys
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(document)
}

var (
	roleName = regexp.MustCompile(`^[^\s:]+$`)
	email    = regexp.MustCompile(`^[^\s@:]+@[^\s@:]+$`)
)

// Workload is one that holds a role.
type Workload struct {
	Role string
	// Issuer is the name of its platform in the broker's policies, and Subject who it
	// is there.
	Issuer, Subject string
}

// ParseWorkload reads the Subject of a workload. It is false for a person's, and for
// anything else that the broker signs.
func ParseWorkload(subject string) (Workload, bool) {
	rest, is := strings.CutPrefix(subject, "workload:")
	role, holder, named := strings.Cut(rest, ":")
	provider, who, whole := strings.Cut(holder, "/")
	provider, err := url.PathUnescape(provider)
	if !is || !named || !whole || err != nil || !roleName.MatchString(role) || provider == "" || who == "" {
		return Workload{}, false
	}
	return Workload{Role: role, Issuer: provider, Subject: who}, true
}

// Subject is who holds a role: role:<role>:<email> for a person, and
// workload:<role>:<issuer>/<subject> for a workload, with the issuer escaped. So
// neither can be taken for the other, nor one role for another. A person's email
// must be verified, since it is all that an upstream knows them by.
func Subject(role string, caller *identity.Caller) (string, error) {
	if !roleName.MatchString(role) {
		return "", fmt.Errorf("role %q cannot be in a token: its name must have no colon and no space", role)
	}
	if caller == nil || caller.Provider == "" || caller.Subject == "" {
		return "", errors.New("a role needs a holder")
	}
	if !principal.Person(caller) {
		return "workload:" + role + ":" + url.PathEscape(caller.Provider) + "/" + caller.Subject, nil
	}
	address, _ := caller.Claims["email"].(string)
	if verified, _ := caller.Claims["email_verified"].(bool); !verified || !email.MatchString(address) {
		return "", errors.New("the person has no verified email")
	}
	return "role:" + role + ":" + strings.ToLower(address), nil
}
