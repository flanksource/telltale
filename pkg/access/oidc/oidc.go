// Package oidc opens whatever trusts the broker as an OpenID Connect issuer: with
// a token that the broker signs, or one that it is exchanged for.
package oidc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// Type is its name in Cedar actions and credentials.
const Type = "oidc"

// Grant is how a signed token is exchanged.
type Grant string

const (
	// TokenExchange swaps one token for another (RFC 8693).
	TokenExchange Grant = "token-exchange"
	// ClientCredentials signs in as a client with the token as its assertion (RFC
	// 7523), as Microsoft Entra has it.
	ClientCredentials Grant = "client-credentials"
)

func (Grant) JSONSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []any{string(TokenExchange), string(ClientCredentials)}}
}

// Role is a token for one audience.
type Role struct {
	Audience string    `json:"audience" clicky:"required,title=Audience,desc=Whom the signed token is for"`
	Exchange *Exchange `json:"exchange,omitempty" clicky:"title=Exchange,desc=Where to swap it for the token to use; leave out to use the signed one"`
}

// Exchange is a token endpoint that takes the signed token.
type Exchange struct {
	URL      string   `json:"url" clicky:"required,title=URL,desc=The token endpoint's https address on the public internet"`
	Grant    Grant    `json:"grant" clicky:"required,title=Grant,desc=token-exchange (RFC 8693) or client-credentials (RFC 7523) as Microsoft Entra has it"`
	ClientID string   `json:"clientId,omitempty" clicky:"title=Client ID,desc=Required for client-credentials"`
	Scopes   []string `json:"scopes,omitempty" clicky:"title=Scopes,desc=Scopes to ask for"`
	Audience string   `json:"audience,omitempty" clicky:"title=Audience,desc=For token-exchange: whom the token to use is for"`
}

func (r *Role) Validate() error {
	errs := []error{credential.Blank("audience", r.Audience)}
	if issuer.Owned(r.Audience) {
		errs = append(errs, fmt.Errorf("audience %q is that of another type of target: use aws or kubernetes, which limit what the token opens", r.Audience))
	}
	if r.Exchange != nil {
		if err := r.Exchange.validate(); err != nil {
			errs = append(errs, fmt.Errorf("exchange: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (e *Exchange) validate() error {
	errs := []error{credential.Known("grant", e.Grant, TokenExchange, ClientCredentials)}
	if err := policy.PublicAddress(e.URL); err != nil {
		errs = append(errs, fmt.Errorf("url: %w", err))
	}
	for _, scope := range e.Scopes {
		if scope == "" || strings.ContainsAny(scope, " \t\r\n") {
			errs = append(errs, fmt.Errorf("scopes: %q is not one scope", scope))
		}
	}
	if e.Grant == ClientCredentials {
		errs = append(errs, credential.Blank("clientId", e.ClientID))
		if e.Audience != "" {
			errs = append(errs, errors.New("audience has no effect with grant client-credentials: use scopes"))
		}
	}
	return errors.Join(errs...)
}

// Supports has no proxy: telltale does not know where the token goes.
func (r *Role) Supports() credential.Support {
	return credential.Support{Access: []credential.Access{credential.Install}}
}

// Issuer signs tokens for any audience that no other type owns.
type Issuer struct {
	Signer *issuer.Issuer
	// Transport must keep nothing.
	Transport http.RoundTripper
}

type token struct {
	Token string `json:"token"`
}

// Check has nothing to look up: the broker signs for everybody who trusts it.
func (i Issuer) Check(role credential.Role) error { return role.Validate() }

func (i Issuer) Issue(ctx context.Context, lease credential.Lease) (*credential.Issued, error) {
	role := lease.Role.(*Role)
	if err := role.Validate(); err != nil {
		return nil, fmt.Errorf("oidc: %w", err)
	}
	subject, err := issuer.Subject(lease.Name, lease.Caller)
	if err != nil {
		return nil, err
	}
	signed, err := i.Signer.Sign(issuer.Token{Subject: subject, Audience: role.Audience, Until: lease.Until})
	if err != nil {
		return nil, err
	}
	if role.Exchange == nil {
		return credential.New(lease, Type, token{signed})
	}
	given, lasting, err := i.exchange(ctx, role.Exchange, signed)
	if err != nil {
		return nil, err
	}
	if lasting > lease.Longest {
		return nil, fmt.Errorf("the token of %s lasts %s, longer than any grant of the role: set its maxDuration to at least that, or have the endpoint make shorter ones", lease.Name, lasting)
	}
	issued, err := credential.New(lease, Type, token{given})
	if err != nil {
		return nil, err
	}
	issued.Expires = i.Signer.Now().Add(lasting)
	return issued, nil
}

func (i Issuer) exchange(ctx context.Context, at *Exchange, signed string) (string, time.Duration, error) {
	form := url.Values{}
	set := func(name, value string) {
		if value != "" {
			form.Set(name, value)
		}
	}
	set("client_id", at.ClientID)
	set("scope", strings.Join(at.Scopes, " "))
	if at.Grant == ClientCredentials {
		set("grant_type", "client_credentials")
		set("client_assertion_type", "urn:ietf:params:oauth:client-assertion-type:jwt-bearer")
		set("client_assertion", signed)
	} else {
		set("grant_type", "urn:ietf:params:oauth:grant-type:token-exchange")
		set("subject_token_type", "urn:ietf:params:oauth:token-type:jwt")
		set("requested_token_type", "urn:ietf:params:oauth:token-type:access_token")
		set("subject_token", signed)
		set("audience", at.Audience)
	}
	var given struct {
		Token   string `json:"access_token"`
		Expires int64  `json:"expires_in"`
	}
	host, err := url.Parse(at.URL)
	if err != nil {
		return "", 0, err
	}
	if err := credential.Ask(ctx, i.Transport, credential.Call{Method: http.MethodPost, URL: at.URL, Header: map[string]string{"Accept": "application/json"}, Form: form, Secrets: []string{signed}}, &given); err != nil {
		return "", 0, fmt.Errorf("exchange the token at %s: %w", host.Host, err)
	}
	// More than a day would overflow, and no role lasts as long.
	if given.Token == "" || given.Expires <= 0 || given.Expires > int64(24*time.Hour/time.Second) {
		return "", 0, fmt.Errorf("the answer of %s lacks a token, or how long it lasts within a day", host.Host)
	}
	return given.Token, time.Duration(given.Expires) * time.Second, nil
}

// Installer puts each token in the variable that somebody named for its role.
type Installer struct{}

func (Installer) Usage() credential.Usage {
	return credential.Usage{Gives: "A token, in the variable that you name with --variable", Several: "A name for each, with --variable role=NAME"}
}

func (Installer) Install(issued []credential.Issued, options credential.Options) (*credential.Installation, error) {
	installation := &credential.Installation{Set: map[string]string{}}
	for _, one := range issued {
		name, err := options.Variable(one.Role)
		if err != nil {
			return nil, err
		}
		made, err := credential.Read[token](one)
		if err != nil {
			return nil, err
		}
		if _, taken := installation.Set[name]; taken {
			return nil, fmt.Errorf("two roles have the variable %s", name)
		}
		installation.Set[name] = made.Token
	}
	return installation, nil
}
