package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/proof"
)

// ErrSignIn is when the broker does not accept the token or its device.
var ErrSignIn = errors.New("sign in with telltale access login")

// ErrUnavailable is when an answer may come if one asks again.
var ErrUnavailable = errors.New("not available now")

type unavailableError struct{ error }

func (e unavailableError) Unwrap() error        { return e.error }
func (e unavailableError) Is(target error) bool { return target == ErrUnavailable }

// Unavailable makes err an ErrUnavailable, and says nothing more.
func Unavailable(err error) error { return unavailableError{err} }

// Temporary reports whether an answer with a status says nothing of the next.
func Temporary(status int) bool {
	return status == http.StatusTooManyRequests || status >= http.StatusInternalServerError
}

const maxAnswer = 4 << 20

// Client asks a broker.
type Client struct {
	Address string
	// Token is the one for Audience that the person has now.
	Token func(ctx context.Context) (string, error)
	// Key is that of this device, or nil for a workload.
	Key *ecdsa.PrivateKey
	// HTTP must not follow redirects.
	HTTP *http.Client
}

// Roles are those that the caller can ask for.
func (c *Client) Roles(ctx context.Context) (roles []access.Explanation, err error) {
	return roles, c.do(ctx, http.MethodGet, "/roles", nil, &roles)
}

// Grants are the caller's open grants and requests.
func (c *Client) Grants(ctx context.Context) (grants []Grant, err error) {
	return grants, c.do(ctx, http.MethodGet, "/grants", nil, &grants)
}

// Grant is one of the caller's, also once it is over.
func (c *Client) Grant(ctx context.Context, id string) (grant Grant, err error) {
	return grant, c.do(ctx, http.MethodGet, "/grants/"+url.PathEscape(id), nil, &grant)
}

// Request asks for a role.
func (c *Client) Request(ctx context.Context, wish Wish) (grant Grant, err error) {
	return grant, c.do(ctx, http.MethodPost, "/grants", wish, &grant)
}

// Credential is a new one of a grant, which starts to use it if nothing has.
func (c *Client) Credential(ctx context.Context, id string) (issued credential.Issued, err error) {
	return issued, c.do(ctx, http.MethodPost, "/grants/"+url.PathEscape(id)+"/credential", nil, &issued)
}

// Revoke ends a grant or a request.
func (c *Client) Revoke(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/grants/"+url.PathEscape(id)+"/revoke", nil, &struct{}{})
}

// Everybodys are the open grants and requests of whose, or of everybody. Like
// RevokeAll, it is for administrators.
func (c *Client) Everybodys(ctx context.Context, whose broker.Whose) (grants []Held, err error) {
	query := url.Values{}
	for name, value := range map[string]string{"person": whose.Person, "device": whose.Device} {
		if value != "" {
			query.Set(name, value)
		}
	}
	return grants, c.do(ctx, http.MethodGet, administration+"/grants?"+query.Encode(), nil, &grants)
}

// RevokeAll ends the sign-ins of whose, and all that they hold.
func (c *Client) RevokeAll(ctx context.Context, whose broker.Whose) (ended Ended, err error) {
	return ended, c.do(ctx, http.MethodPost, administration+"/revoke", whose, &ended)
}

func (c *Client) do(ctx context.Context, method, path string, body, into any) error {
	var sent []byte
	if body != nil {
		var err error
		if sent, err = json.Marshal(body); err != nil {
			return err
		}
	}
	r, err := http.NewRequestWithContext(ctx, method, c.Address+Path+path, bytes.NewReader(sent))
	if err != nil {
		return err
	}
	token, err := c.Token(ctx)
	if err != nil {
		return err
	}
	scheme := "Bearer"
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if c.Key != nil {
		made, err := proof.New(c.Key, proof.Request{Method: method, URL: c.Address + r.URL.EscapedPath(), Token: token}, time.Now())
		if err != nil {
			return err
		}
		scheme = proof.Header
		r.Header.Set(proof.Header, made)
	}
	r.Header.Set("Authorization", scheme+" "+token)
	answer, err := c.HTTP.Do(r)
	if err != nil {
		return Unavailable(fmt.Errorf("ask the broker: %w", err))
	}
	defer func() { _ = answer.Body.Close() }()
	text, err := io.ReadAll(io.LimitReader(answer.Body, maxAnswer))
	if err != nil {
		return Unavailable(fmt.Errorf("read the broker's answer: %w", err))
	}
	if answer.StatusCode == http.StatusOK {
		if err := json.Unmarshal(text, into); err != nil {
			return fmt.Errorf("read the broker's answer: %w", err)
		}
		return nil
	}
	return refusal(answer, text)
}

func refusal(answer *http.Response, text []byte) error {
	var told Problem
	if err := json.Unmarshal(text, &told); err != nil || told.Message == "" {
		told.Message = "it answered " + answer.Status
	}
	if answer.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("the broker: %s: %w", told.Message, ErrSignIn)
	}
	err := fmt.Errorf("the broker: %s", told.Message)
	if Temporary(answer.StatusCode) {
		return Unavailable(err)
	}
	return err
}
