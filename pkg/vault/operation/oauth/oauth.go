// Package oauth issues access tokens of an account that somebody signed in to, with
// the refresh token of that login.
package oauth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

const (
	// spare is how long a token that is given again still lasts, or half of its life
	// if that is less.
	spare = 5 * time.Minute
	// patience is how long the service has to answer.
	patience = 30 * time.Second
)

// ErrEnded is for a login that the service no longer takes.
var ErrEnded = errors.New("the login has ended: sign in again, and put the new login in place of this one")

// Login is the secret, in JSON.
type Login struct {
	TokenURL     string   `json:"tokenUrl"`
	Client       Client   `json:"client"`
	RefreshToken string   `json:"refreshToken"`
	Scopes       []string `json:"scopes,omitempty"`
	// Resource is what the tokens are for, for a service that has several (RFC 8707).
	Resource string `json:"resource,omitempty"`
}

// Client is the app that the account was signed in to with.
type Client struct {
	ID     string `json:"id"`
	Secret string `json:"secret,omitempty"`
	// Basic sends them in the Authorization header rather than in the form.
	Basic bool `json:"basic,omitempty"`
}

// Operation has no settings. Its lock has to be held from before the secret is read:
// a service can end a login when it sees a refresh token again that it replaced.
type Operation struct {
	lock  sync.Mutex
	login [sha256.Size]byte
	made  time.Time
	token *operation.Token
}

func (o *Operation) Lock()   { o.lock.Lock() }
func (o *Operation) Unlock() { o.lock.Unlock() }

func (o *Operation) Validate() error { return nil }

func (o *Operation) Kind() policy.OperationKind { return policy.Issue }

// Do gives everybody one token until shortly before it ends.
func (o *Operation) Do(ctx context.Context, use operation.Use) (any, error) {
	now := use.Now()
	if o.token != nil && o.login == sha256.Sum256(use.Secret) && !now.Before(o.made) &&
		o.token.ExpiresAt.Sub(now) > min(spare, o.token.ExpiresAt.Sub(o.made)/2) {
		given := *o.token
		return &given, nil
	}
	if use.Replace == nil {
		return nil, errors.New("a login can only be used where a new refresh token can be saved")
	}
	login, err := read(use.Secret)
	if err != nil {
		return nil, err
	}
	// The service may have replaced the refresh token by the time that the caller
	// leaves, and the new one must not be lost.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), patience)
	defer cancel()
	answer, err := login.renew(ctx, use)
	if err != nil {
		return nil, err
	}
	secret := use.Secret
	if answer.RefreshToken != "" && answer.RefreshToken != login.RefreshToken {
		login.RefreshToken = answer.RefreshToken
		if secret, err = json.Marshal(login); err != nil {
			return nil, err
		}
		defer clear(secret)
		if err := use.Replace(secret); err != nil {
			return nil, err
		}
	}
	if answer.AccessToken == "" || !strings.EqualFold(answer.TokenType, "bearer") {
		return nil, errors.New("the service gives no bearer token")
	}
	if answer.ExpiresIn <= 0 {
		return nil, errors.New("the service does not say when the token ends")
	}
	o.login, o.made = sha256.Sum256(secret), now
	o.token = &operation.Token{Token: answer.AccessToken, ExpiresAt: now.Add(time.Duration(answer.ExpiresIn) * time.Second).Truncate(time.Second)}
	given := *o.token
	return &given, nil
}

func read(secret []byte) (*Login, error) {
	var login Login
	decoder := json.NewDecoder(bytes.NewReader(secret))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&login); err != nil {
		return nil, errors.New("the secret is not a login in JSON, with a tokenUrl, a client and a refreshToken")
	}
	address, err := url.Parse(login.TokenURL)
	if err != nil || address.Scheme != "https" || address.Host == "" || address.User != nil || address.Fragment != "" {
		return nil, errors.New("the login needs a plain https tokenUrl")
	}
	if login.RefreshToken == "" || login.Client.ID == "" {
		return nil, errors.New("the login needs a refreshToken and a client.id")
	}
	return &login, nil
}

type answer struct {
	Error        string `json:"error"`
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

// renew never has the service's own words in an error: they could repeat a token.
func (l *Login) renew(ctx context.Context, use operation.Use) (*answer, error) {
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {l.RefreshToken}}
	if len(l.Scopes) > 0 {
		form.Set("scope", strings.Join(l.Scopes, " "))
	}
	if l.Resource != "" {
		form.Set("resource", l.Resource)
	}
	if !l.Client.Basic {
		form.Set("client_id", l.Client.ID)
		if l.Client.Secret != "" {
			form.Set("client_secret", l.Client.Secret)
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, l.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, errors.New("the login's tokenUrl cannot be used")
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if l.Client.Basic {
		request.SetBasicAuth(url.QueryEscape(l.Client.ID), url.QueryEscape(l.Client.Secret))
	}
	status, body, err := use.Send(request)
	if err != nil {
		return nil, fmt.Errorf("renew the login: %w", err)
	}
	var got answer
	unread := json.Unmarshal(body, &got)
	// Some services refuse with status 200.
	switch got.Error {
	case "invalid_grant", "invalid_client", "unauthorized_client":
		return nil, ErrEnded
	}
	if status != http.StatusOK || got.Error != "" {
		return nil, fmt.Errorf("the service does not renew the login: status %d", status)
	}
	if unread != nil {
		return nil, errors.New("the service's answer cannot be read")
	}
	return &got, nil
}
