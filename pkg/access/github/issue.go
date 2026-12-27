package github

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/access/credential"
)

const (
	api = "https://api.github.com"
	// lifetime is that of every token of an App. GitHub makes no shorter ones.
	lifetime = time.Hour
	// assertion is how long the App's own signature lasts, of at most 10 minutes.
	assertion = 5 * time.Minute
	// skew is how far GitHub's clock can be behind.
	skew = time.Minute
)

var headers = map[string]string{"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28", "User-Agent": "telltale"}

// Installed is a GitHub App on one organization or account.
type Installed struct {
	// ClientID is that of the App, or its App ID.
	ClientID       string `json:"client_id"`
	InstallationID int64  `json:"installation_id"`
	// Key names its private key, for the Sign of an Issuer.
	Key string `json:"key"`
}

// ParseApps reads Apps by the names that roles have for them. There may be none.
func ParseApps(text string) (map[string]Installed, error) {
	if text == "" {
		return nil, nil
	}
	var apps map[string]Installed
	if err := json.Unmarshal([]byte(text), &apps, json.RejectUnknownMembers(true)); err != nil {
		// The error could quote a key that somebody put here.
		return nil, errors.New("it is not a JSON object with a client_id, an installation_id and a key for each App")
	}
	for name, app := range apps {
		if app.ClientID == "" || app.InstallationID < 1 {
			return nil, fmt.Errorf("%q needs a client_id and an installation_id", name)
		}
		if app.Key == "" || strings.Contains(app.Key, "PRIVATE KEY") {
			return nil, fmt.Errorf("%q: key must name a secret, and not be one", name)
		}
	}
	return apps, nil
}

// Issuer makes tokens of Apps, by the names that roles have for them.
type Issuer struct {
	Apps map[string]Installed
	// Sign has the key of an App sign.
	Sign Sign
	// Transport must keep nothing.
	Transport http.RoundTripper
	Now       func() time.Time
}

// Sign signs a SHA-256 digest with the key that a name stands for, as RS256 does.
type Sign func(ctx context.Context, key string, digest []byte) ([]byte, error)

// Secrets signs with keys that secret reads by their names, in PEM.
func Secrets(secret func(name string) (string, error)) Sign {
	return func(_ context.Context, name string, digest []byte) ([]byte, error) {
		text, err := secret(name)
		if err != nil {
			return nil, err
		}
		key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(text))
		if err != nil {
			return nil, errors.New("it is not an RSA key in PEM")
		}
		return rsa.SignPKCS1v15(nil, key, crypto.SHA256, digest)
	}
}

// Assertion is what an App proves with that it is this App, for a few minutes.
func Assertion(ctx context.Context, app Installed, sign Sign, now time.Time) (string, error) {
	made := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": app.ClientID, "iat": now.Add(-skew).Unix(), "exp": now.Add(assertion).Unix()})
	text, err := made.SigningString()
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(text))
	signature, err := sign(ctx, app.Key, digest[:])
	if err != nil {
		return "", err
	}
	return text + "." + made.EncodeSegment(signature), nil
}

type token struct {
	Token string `json:"token"`
	// Ends is when GitHub ends it, which can be after the lease.
	Ends time.Time `json:"ends"`
}

// Check refuses a role of an App that is not among Apps. A key is read only as it
// is needed: the broker starts for each request.
func (i *Issuer) Check(role credential.Role) error {
	_, err := i.app(role)
	return err
}

func (i *Issuer) app(role credential.Role) (Installed, error) {
	app := role.(*Role).App
	if app == nil {
		return Installed{}, errors.New("github: only an App has tokens to give")
	}
	installed, found := i.Apps[app.Credential]
	if !found {
		return Installed{}, fmt.Errorf("GitHub App %q is not one that this broker knows", app.Credential)
	}
	return installed, nil
}

// Issue asks GitHub for a token of the role's repositories and permissions alone.
func (i *Issuer) Issue(ctx context.Context, lease credential.Lease) (*credential.Issued, error) {
	installed, err := i.app(lease.Role)
	if err != nil {
		return nil, err
	}
	app := lease.Role.(*Role).App
	// Without these GitHub would give everything that the App can do.
	if err := lease.Role.Validate(); err != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	now := i.Now()
	signed, err := Assertion(ctx, installed, i.Sign, now)
	if err != nil {
		return nil, fmt.Errorf("the key of GitHub App %q: %w", app.Credential, err)
	}
	var given struct {
		Token   string    `json:"token"`
		Expires time.Time `json:"expires_at"`
	}
	if err := credential.Ask(ctx, i.Transport, credential.Call{
		Method: http.MethodPost, URL: api + "/app/installations/" + strconv.FormatInt(installed.InstallationID, 10) + "/access_tokens", Bearer: signed, Header: headers,
		JSON: map[string]any{"repositories": app.Repositories, "permissions": app.Permissions},
	}, &given); err != nil {
		return nil, fmt.Errorf("ask GitHub for a token of %s: %w", app.Credential, err)
	}
	if given.Token == "" || !given.Expires.After(now) {
		return nil, errors.New("the answer of GitHub lacks a token or its end")
	}
	issued, err := credential.New(lease, Type, token{given.Token, given.Expires})
	if err != nil {
		return nil, err
	}
	// With the lease, so that whoever goes on using it has the grant checked again.
	if given.Expires.Before(issued.Expires) {
		issued.Expires = given.Expires
	}
	return issued, nil
}
