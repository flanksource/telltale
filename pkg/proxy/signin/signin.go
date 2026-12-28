// Package signin is an OAuth authorization server for people. It has them sign
// in with a provider, such as Google, and gives their client tokens of its own,
// each for one server beside it, such as an MCP server. The provider's tokens go
// no further than here.
package signin

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
)

const (
	approvalPath = "/approve"
	callbackPath = "/callback"

	// An access token is checked at each request, so ending a grant ends it at
	// once. It is short because it travels with each request.
	accessLifetime = 15 * time.Minute
	codeLifetime   = time.Minute
	signInLifetime = 10 * time.Minute
	maxForm        = 16 << 10
	maxState       = 2 << 10
)

// Options are what a server is made of.
type Options struct {
	// Address is its own, such as https://mcp.example.com. Each server that it
	// gives tokens for is at /<name><Suffix> under it.
	Address string
	Suffix  string
	// Purpose is what a person allows their client, for the page that asks them:
	// "It will be able to <Purpose>, for up to 30 days."
	Purpose string
	// Lifetime is when a person must sign in again, in whole hours, however often
	// their client refreshes: the provider is asked only then whether they are
	// still there.
	Lifetime time.Duration
	Provider Provider
	// Database holds the tables of Schema: SQLite, or D1.
	Database *sql.DB
	// Client is the client that a client_id names.
	Client func(ctx context.Context, id string) (*oauth.Client, error)
	// Server reports whether there is a server of a name, and Permits
	// whether a person may use it at all.
	Server  func(ctx context.Context, name string) (bool, error)
	Permits func(ctx context.Context, caller *identity.Caller, server string) (bool, error)
	// Groups are the groups that a person is in now, for the claim "groups". They
	// are asked for at sign-in and each time that a token is used, and never kept.
	// Without it, a person has those that the provider's token names.
	Groups func(ctx context.Context, caller *identity.Caller) ([]string, error)
	// Proof checks the DPoP header of a request to /token, but for the access
	// token that there is none of yet, and gives the thumbprint of the key that
	// signed it (RFC 9449). With it, a client must name its key as it starts, and
	// prove that it has it for each token. Without it, whoever has a token can
	// use it.
	Proof func(r *http.Request) (key string, err error)
	// Exchange answers requests to /token that bring a token of another issuer
	// (RFC 8693), whose form has been read. Without it they are refused.
	Exchange http.HandlerFunc
	Log      func(Entry)
	// Now is time.Now, but for tests.
	Now func() time.Time
}

// Entry is one line of the log. It never holds a token or a code.
type Entry struct {
	Event  string            `json:"event"`
	Caller map[string]string `json:"caller,omitempty"`
	Client string            `json:"client,omitempty"`
	Server string            `json:"server,omitempty"`
	Allow  bool              `json:"allow"`
	Reason string            `json:"reason,omitempty"`
}

// Server is the authorization server.
type Server struct {
	Options
	// browser and key are there once it is opened.
	browser *oauth.Browser
	key     [32]byte
}

// New is a server at one address.
func New(options Options) (*Server, error) {
	if options.Database == nil || options.Client == nil || options.Server == nil || options.Permits == nil || options.Log == nil {
		return nil, errors.New("sign-in needs a database, a way to find clients and servers, policies and a log")
	}
	address, err := url.Parse(options.Address)
	if err != nil || address.Scheme != "https" || address.Host == "" || address.Path != "" || address.RawQuery != "" || address.Fragment != "" || address.User != nil {
		return nil, fmt.Errorf("the address of sign-in must be https and a host alone, such as https://mcp.example.com, not %q", options.Address)
	}
	if options.Purpose == "" || options.Lifetime < time.Hour || options.Lifetime%time.Hour != 0 {
		return nil, errors.New("sign-in needs its purpose, and a lifetime in whole hours")
	}
	if options.Suffix != "" && !strings.HasPrefix(options.Suffix, "/") {
		return nil, fmt.Errorf("the suffix of a server's address must start with /, not %q", options.Suffix)
	}
	if err := options.Provider.validate(); err != nil {
		return nil, err
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	return &Server{Options: options}, nil
}

// opened is the server with what signing somebody in takes: the provider's
// secret, and keys made from it, so that there is no other to keep. A new
// secret ends only the sign-ins that are under way.
func (s *Server) opened(ctx context.Context) (*Server, error) {
	provider, err := s.Provider.known(ctx)
	if err != nil {
		return nil, err
	}
	open := *s
	open.Provider = provider
	if open.key, err = derive(provider.Secret, "telltale sign-in"); err != nil {
		return nil, err
	}
	cookies, err := derive(provider.Secret, "telltale sign-in cookies")
	if err != nil {
		return nil, err
	}
	open.browser = oauth.NewBrowser(cookies, s.Address)
	return &open, nil
}

// opening has handle answer with the server opened.
func (s *Server) opening(handle func(*Server, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		open, err := s.opened(r.Context())
		if err != nil {
			s.fail(w, "read the sign-in provider's client", err)
			return
		}
		handle(open, w, r)
	}
}

func derive(secret, purpose string) (key [32]byte, err error) {
	derived, err := hkdf.Key(sha256.New, []byte(secret), nil, purpose, len(key))
	copy(key[:], derived)
	return key, err
}

// Ready reads the tables, the provider's client and what the provider
// publishes. It does not try the provider's secret.
func (s *Server) Ready(ctx context.Context) error {
	if _, err := s.find(ctx, kindAccess, ""); err != nil {
		return fmt.Errorf("the tables of sign-in: %w", err)
	}
	if s.Proof != nil {
		if _, err := s.keyOf(ctx, ""); err != nil {
			return fmt.Errorf("the tables of sign-in: %w", err)
		}
	}
	if _, err := s.Provider.known(ctx); err != nil {
		return err
	}
	_, err := s.Provider.discover(ctx)
	return err
}

// Handles reports whether a path is the server's.
func Handles(path string) bool {
	switch path {
	case oauth.AuthorizationPath, approvalPath, callbackPath, oauth.TokenPath, oauth.ServerMetadataPath:
		return true
	}
	return strings.HasPrefix(path, oauth.ResourceMetadataPath+"/")
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch path := r.URL.Path; path {
	case oauth.AuthorizationPath:
		method(w, r, http.MethodGet, s.opening((*Server).authorize))
	case approvalPath:
		method(w, r, http.MethodPost, s.opening((*Server).approve))
	case callbackPath:
		method(w, r, http.MethodGet, s.opening((*Server).callback))
	case oauth.TokenPath:
		oauth.CORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { method(w, r, http.MethodPost, s.token) })).ServeHTTP(w, r)
	case oauth.ServerMetadataPath:
		oauth.CORS(s.metadata()).ServeHTTP(w, r)
	default:
		oauth.CORS(http.HandlerFunc(s.resource)).ServeHTTP(w, r)
	}
}

// metadata describes the server to clients.
func (s *Server) metadata() oauth.ServerMetadata {
	metadata := oauth.NewServerMetadata(s.Address, false)
	if s.Exchange != nil {
		metadata.GrantTypes = append(metadata.GrantTypes, oauth.GrantTypeExchange)
	}
	if s.Proof != nil {
		metadata.ProofAlgorithms = []string{"ES256"}
	}
	return metadata
}

func method(w http.ResponseWriter, r *http.Request, allowed string, handle http.HandlerFunc) {
	if r.Method != allowed {
		w.Header().Set("Allow", allowed)
		http.Error(w, "use "+allowed, http.StatusMethodNotAllowed)
		return
	}
	handle(w, r)
}

// resource describes the server whose address follows the well-known path.
func (s *Server) resource(w http.ResponseWriter, r *http.Request) {
	resource := s.Address + strings.TrimPrefix(r.URL.Path, oauth.ResourceMetadataPath)
	if _, err := s.serverAt(r.Context(), resource); err != nil {
		oauth.WriteError(w, http.StatusNotFound, "not_found", "there is no server at this address")
		return
	}
	oauth.NewResourceMetadata(s.Address, resource).ServeHTTP(w, r)
}

var errNoServer = errors.New("resource must be the address of one server here")

// serverAt is the name of the server at an address.
func (s *Server) serverAt(ctx context.Context, resource string) (string, error) {
	name, under := strings.CutPrefix(resource, s.Address+"/")
	name, whole := strings.CutSuffix(name, s.Suffix)
	if !under || !whole || name == "" || strings.ContainsAny(name, "/%?#") {
		return "", errNoServer
	}
	there, err := s.Server(ctx, name)
	if err != nil {
		return "", err
	}
	if !there {
		return "", errNoServer
	}
	return name, nil
}

func (s *Server) path(server string) string { return "/" + server + s.Suffix }

// Challenge is the WWW-Authenticate header that leads a client to sign in for a
// server.
func (s *Server) Challenge(server string) string {
	return oauth.Challenge(s.Address, s.path(server))
}

// tokenPrefix tells the server's tokens from those that workloads bring, and
// lets a scanner find one that leaked.
const tokenPrefix = "telltale_"

// Issued reports whether a token looks like one of the server's.
func Issued(token string) bool { return strings.HasPrefix(token, tokenPrefix) }

// Caller is the person that an access token for one server speaks for.
func (s *Server) Caller(ctx context.Context, token, server string) (*identity.Caller, error) {
	t, err := s.find(ctx, kindAccess, token)
	switch {
	case err != nil:
		return nil, err
	case t == nil || s.over(t.expires) || s.over(t.grant.expires):
		return nil, errors.New("it is unknown or has expired")
	case t.grant.server != server:
		return nil, errors.New("it is for another server")
	}
	caller, err := t.grant.caller()
	if err != nil {
		return nil, err
	}
	caller.ExpiresAt = time.Unix(t.expires, 0)
	if err := s.group(ctx, caller); err != nil {
		return nil, err
	}
	return caller, nil
}

func (s *Server) over(at int64) bool { return s.Now().Unix() >= at }

// secret is a new token, code or ID that nobody can guess.
func secret(prefix string) string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // it never fails
	return prefix + base64.RawURLEncoding.EncodeToString(raw)
}

// hash is what is kept of a secret: enough to know it again.
func hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// bound is a value that only this server can make for a sign-in, so that it
// need not be kept.
func (s *Server) bound(purpose, id string) string {
	mac := hmac.New(sha256.New, s.key[:])
	_, _ = mac.Write([]byte(purpose + "\x00" + id))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// challengeOf is the S256 challenge of a PKCE verifier.
func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// isHash is whether text is a SHA-256 hash as OAuth writes one.
func isHash(text string) bool {
	sum, err := base64.RawURLEncoding.Strict().DecodeString(text)
	return err == nil && len(sum) == sha256.Size
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func describe(caller *identity.Caller) map[string]string {
	known := map[string]string{"issuer": caller.Provider, "sub": caller.Subject}
	if email, ok := caller.Claims["email"].(string); ok {
		known["email"] = email
	}
	return known
}
