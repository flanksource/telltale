package signin

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Google is the issuer of Google's sign-in, for work and personal accounts.
const Google = "https://accounts.google.com"

// Provider is who people sign in with: any that speaks OpenID Connect.
type Provider struct {
	// Name is how policies know the provider.
	Name string
	// Issuer is its address, whose documents say where everything else is.
	Issuer string
	// ClientID and Secret are what it knows the gateway by.
	ClientID, Secret string
	// Client, in place of both, gives them when somebody signs in, so that
	// everything else goes on while wherever they are kept is out of reach.
	Client func(ctx context.Context) (id, secret string, err error)
	// Require are claims that a person's token must have, such as the hd of a
	// Google Workspace. Without any, everybody with an account gets as far as
	// the policies.
	Require map[string]string
	// Documents reads what the provider publishes, and may keep it for a while.
	Documents http.RoundTripper
	// Transport exchanges codes. It must keep nothing.
	Transport http.RoundTripper
}

func (p Provider) validate() error {
	if p.Client != nil && p.ClientID == "" {
		p.ClientID, p.Secret = "later", "later"
	}
	if p.Name == "" || p.ClientID == "" || p.Secret == "" || p.Documents == nil || p.Transport == nil {
		return errors.New("a sign-in provider needs a name, a client ID, its secret and a way to reach it")
	}
	return p.identity("").Validate()
}

// known is the provider with its client's ID and secret.
func (p Provider) known(ctx context.Context) (Provider, error) {
	if p.Client == nil {
		return p, nil
	}
	var err error
	if p.ClientID, p.Secret, err = p.Client(ctx); err != nil {
		return p, fmt.Errorf("the client of %s: %w", p.Name, err)
	}
	if p.ClientID == "" || p.Secret == "" {
		return p, fmt.Errorf("the client of %s has no ID or secret", p.Name)
	}
	return p, nil
}

func (p Provider) identity(keys string) identity.Config {
	return identity.Config{Name: p.Name, Issuer: p.Issuer, Audience: p.ClientID, JWKS: keys, Require: p.Require}
}

const providerTimeout = 8 * time.Second

type endpoints struct {
	Issuer        string `json:"issuer"`
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
	Keys          string `json:"jwks_uri"`
}

// discover reads where the provider has what.
func (p Provider) discover(ctx context.Context) (endpoints, error) {
	var found endpoints
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(p.Issuer, "/")+"/.well-known/openid-configuration", nil)
	if err != nil {
		return found, err
	}
	if err := p.read(p.Documents, r, &found); err != nil {
		return found, fmt.Errorf("the documents of %s: %w", p.Name, err)
	}
	if found.Issuer != p.Issuer {
		return found, fmt.Errorf("the documents of %s are for %q", p.Name, found.Issuer)
	}
	for _, address := range []string{found.Authorization, found.Token, found.Keys} {
		if u, err := url.Parse(address); err != nil || u.Scheme != "https" || u.Host == "" {
			return found, fmt.Errorf("the documents of %s have an address that is not https", p.Name)
		}
	}
	return found, nil
}

// start is where to send a browser to sign in.
func (p Provider) start(at endpoints, redirect, state, nonce, challenge string) string {
	query := url.Values{
		"response_type": {"code"}, "client_id": {p.ClientID}, "redirect_uri": {redirect}, "scope": {"openid email profile"},
		"state": {state}, "nonce": {nonce}, "code_challenge": {challenge}, "code_challenge_method": {"S256"},
		// Many people have an account of their own beside the one for work.
		"prompt": {"select_account"},
	}
	if domain := p.Require["hd"]; domain != "" {
		query.Set("hd", domain)
	}
	separator := "?"
	if strings.Contains(at.Authorization, "?") {
		separator = "&"
	}
	return at.Authorization + separator + query.Encode()
}

// finish gives who signed in, for the code that the browser came back with.
func (p Provider) finish(ctx context.Context, redirect, code, nonce, verifier string) (*identity.Caller, error) {
	at, err := p.discover(ctx)
	if err != nil {
		return nil, err
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirect},
		"client_id": {p.ClientID}, "client_secret": {p.Secret}, "code_verifier": {verifier},
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, at.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "application/json")
	var given struct {
		IDToken string `json:"id_token"`
	}
	if err := p.read(p.Transport, r, &given); err != nil {
		return nil, fmt.Errorf("%s did not take the code: %w", p.Name, err)
	}
	keys, err := identity.New(p.identity(at.Keys), p.Documents)
	if err != nil {
		return nil, err
	}
	caller, err := keys.Verify(given.IDToken)
	if err != nil {
		return nil, fmt.Errorf("the token of %s: %w", p.Name, err)
	}
	if got, _ := caller.Claims["nonce"].(string); !same(got, nonce) {
		return nil, fmt.Errorf("the token of %s is for another sign-in", p.Name)
	}
	return caller, nil
}

// read does r and decodes the answer. The error has the provider's own code at
// most, and nothing that was sent.
func (p Provider) read(transport http.RoundTripper, r *http.Request, into any) error {
	client := http.Client{Transport: transport, Timeout: providerTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(r)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		var refusal struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &refusal)
		return fmt.Errorf("it answered %d %.64q", response.StatusCode, refusal.Error)
	}
	if err := json.Unmarshal(body, into); err != nil {
		return errors.New("its answer is not the JSON it should be")
	}
	return nil
}
