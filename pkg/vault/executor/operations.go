package executor

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/holder"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

type group = policy.Group

// perform rebuilds the secret, does the one operation, and clears it. What it
// gives back or reports never has the secret in it.
func (v *Vault) perform(ctx context.Context, c *holder.Case, o *offer, shares []envelope.Released) (result any, err error) {
	secret, err := c.Envelope.Body.Open(o.key, []byte(o.id), shares)
	if err != nil {
		return nil, err
	}
	defer clear(secret)
	switch c.Operation.Kind {
	case policy.Sign:
		result, err = sign(secret, c.Request.Body.Input)
	case policy.Issue:
		result, err = v.issue(ctx, secret, c.Operation.GitHub, c.Request.Body.Input)
	case policy.Call:
		result, err = v.call(ctx, secret, c.Operation.HTTP, c.Request.Body.Input)
	case policy.Reshare:
		result, err = v.reshare(ctx, secret, c)
	default:
		return nil, fmt.Errorf("this vault cannot do %s", c.Operation.Kind)
	}
	if err != nil && reveals([]byte(err.Error()), secret) {
		return nil, errors.New("the operation failed, with an error that has the secret in it")
	}
	return result, err
}

// reveals finds a secret in a text, also in the usual encodings.
func reveals(text, secret []byte) bool {
	secret = bytes.TrimSpace(secret)
	if len(secret) == 0 {
		return false
	}
	quoted, _ := json.Marshal(string(secret))
	for _, form := range [][]byte{secret, bytes.Trim(quoted, `"`), []byte(url.QueryEscape(string(secret))), []byte(hex.EncodeToString(secret)),
		[]byte(base64.RawStdEncoding.EncodeToString(secret)), []byte(base64.RawURLEncoding.EncodeToString(secret))} {
		if bytes.Contains(text, form) {
			return true
		}
	}
	return false
}

func text(input map[string]any, name string) (string, error) {
	value, isText := input[name].(string)
	if !isText || value == "" {
		return "", fmt.Errorf("the request needs %s", name)
	}
	return value, nil
}

func privateKey(secret []byte) (crypto.Signer, error) {
	block, _ := pem.Decode(secret)
	if block == nil {
		return nil, errors.New("the secret is not a private key in PEM")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("the secret is not a PKCS #1 or #8 private key")
	}
	switch key := parsed.(type) {
	case *rsa.PrivateKey:
		return key, nil
	case *ecdsa.PrivateKey:
		return key, nil
	}
	return nil, fmt.Errorf("a %T cannot sign a digest", parsed)
}

// Signature is the result of sign.
type Signature struct {
	Signature []byte `json:"signature"`
	PublicKey []byte `json:"publicKey"`
}

func sign(secret []byte, input map[string]any) (*Signature, error) {
	encoded, err := text(input, "sha256")
	if err != nil {
		return nil, err
	}
	digest, err := hex.DecodeString(encoded)
	if err != nil || len(digest) != sha256.Size {
		return nil, errors.New("sha256 is not a digest in hexadecimal")
	}
	key, err := privateKey(secret)
	if err != nil {
		return nil, err
	}
	signature, err := key.Sign(rand.Reader, digest, crypto.SHA256)
	if err != nil {
		return nil, err
	}
	public, err := x509.MarshalPKIXPublicKey(key.Public())
	return &Signature{Signature: signature, PublicKey: public}, err
}

// Token is the result of issue.
type Token struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// issue gets a GitHub token for one repository, which lasts an hour.
func (v *Vault) issue(ctx context.Context, secret []byte, app *policy.GitHub, input map[string]any) (*Token, error) {
	repository, err := text(input, "repository")
	if err != nil {
		return nil, err
	}
	key, err := privateKey(secret)
	if err != nil {
		return nil, err
	}
	now := v.Node.Now()
	assertion, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": app.AppID, "iat": now.Add(-time.Minute).Unix(), "exp": now.Add(5 * time.Minute).Unix()}).SignedString(key)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]any{"repositories": []string{repository}, "permissions": app.Permissions})
	if err != nil {
		return nil, err
	}
	api := app.API
	if api == "" {
		api = "https://api.github.com"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(api, "/")+"/app/installations/"+url.PathEscape(app.InstallationID)+"/access_tokens", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Authorization", "Bearer "+assertion)
	status, answer, err := v.send(request)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated {
		return nil, fmt.Errorf("GitHub gives no token: status %d", status)
	}
	var token Token
	if err := json.Unmarshal(answer, &token); err != nil || token.Token == "" {
		return nil, errors.New("GitHub gives no token that can be read")
	}
	return &token, nil
}

func (v *Vault) send(request *http.Request) (status int, answer []byte, err error) {
	client := *v.Outside
	// A redirect could take the secret somewhere else.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	answer, err = io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, answer, err
}

// Answer is the result of call.
type Answer struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// call makes one request with the secret in a header, below the policy's URL.
func (v *Vault) call(ctx context.Context, secret []byte, to *policy.HTTP, input map[string]any) (*Answer, error) {
	method, err := text(input, "method")
	if err != nil {
		return nil, err
	}
	below, err := text(input, "path")
	if err != nil {
		return nil, err
	}
	target, err := url.Parse(to.URL)
	if err != nil {
		return nil, err
	}
	relative, err := url.Parse(below)
	if err != nil || relative.IsAbs() || relative.Host != "" || strings.Contains(relative.Path, "..") {
		return nil, errors.New("path has to be one below the policy's url")
	}
	target.Path, target.RawQuery = path.Join("/", target.Path, relative.Path), relative.RawQuery
	body, _ := input["body"].(string)
	request, err := http.NewRequestWithContext(ctx, method, target.String(), strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set(to.Header, to.Prefix+string(bytes.TrimSpace(secret)))
	status, answer, err := v.send(request)
	if err != nil {
		return nil, err
	}
	if reveals(answer, secret) {
		return nil, errors.New("the answer has the secret in it")
	}
	return &Answer{Status: status, Body: string(answer)}, nil
}

// Reshared is the result of reshare.
type Reshared struct {
	Version int `json:"version"`
}

// reshare splits the secret again, for the members of the policy in force.
func (v *Vault) reshare(ctx context.Context, secret []byte, c *holder.Case) (*Reshared, error) {
	sealed, err := Seal(c.State, c.Request.Body.Secret, c.Envelope.Body.Version+1, secret)
	if err != nil {
		return nil, err
	}
	_, err = v.Node.State(ctx, vault.KindEnvelope, c.Policy.Policy.Spec.Organizations, sealed)
	return &Reshared{Version: sealed.Version}, err
}

// Seal splits a secret for the policy that is in force for it.
func Seal(state *vault.State, name string, version int, secret []byte) (*envelope.Envelope, error) {
	inForce := state.InForce[name]
	if inForce == nil {
		return nil, fmt.Errorf("no policy is for secret %s", name)
	}
	digest, err := inForce.Body.Policy.Digest()
	if err != nil {
		return nil, err
	}
	var groups []envelope.Group
	for _, g := range inForce.Body.Policy.Spec.Groups {
		sealed := envelope.Group{Name: g.Name, Need: g.Need}
		for _, name := range g.Members {
			member := state.Holder(&inForce.Body, name)
			if member == nil {
				return nil, fmt.Errorf("%s is not as it was when the policy was signed", name)
			}
			if member.Suspended != "" {
				return nil, fmt.Errorf("%s is suspended: %s", member.ID(), member.Suspended)
			}
			sealed.Members = append(sealed.Members, envelope.Member{Name: name, Key: member.ShareKey})
		}
		groups = append(groups, sealed)
	}
	return envelope.Seal(envelope.Header{Secret: name, Version: version, Policy: digest}, groups, secret)
}
