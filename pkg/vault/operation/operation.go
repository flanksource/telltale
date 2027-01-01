// Package operation does things with a secret, so that nobody has to be given it.
// Each kind is a package of its own below this one, and package kinds has all of
// them.
package operation

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Operation is one thing that can be done with a secret, with its settings. One that
// uses Replace is a sync.Locker too, which whoever calls Do holds from before the
// secret is read.
type Operation interface {
	// Validate finds settings that cannot work, without the secret.
	Validate() error
	Kind() policy.OperationKind
	// Do gives a result that goes to whoever asked, as JSON.
	Do(ctx context.Context, use Use) (any, error)
}

// Use is a secret, what somebody asks to have done with it, and what doing that
// takes.
type Use struct {
	Secret []byte
	Input  map[string]any
	HTTP   *http.Client
	Now    func() time.Time
	// Replace keeps another secret in place of this one. It is nil where a secret
	// cannot change.
	Replace func(secret []byte) error
}

// Token is the result of an operation that issues one.
type Token struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Do does an operation. Its error never has the secret in it.
func Do(ctx context.Context, o Operation, use Use) (any, error) {
	result, err := o.Do(ctx, use)
	if err != nil && Reveals([]byte(err.Error()), use.Secret) {
		return nil, errors.New("the operation failed, with an error that has the secret in it")
	}
	return result, err
}

// Registry makes empty settings of each kind, by the name that they have in a
// file.
type Registry map[string]func() Operation

// Read takes the operations of one secret in JSON, by their names here. There is
// one of a kind at most, so that asking for a kind says which.
func (r Registry) Read(settings map[string]json.RawMessage) (map[policy.OperationKind]Operation, error) {
	read := map[policy.OperationKind]Operation{}
	for _, name := range slices.Sorted(maps.Keys(settings)) {
		empty := r[name]
		if empty == nil {
			return nil, fmt.Errorf("there is no operation %q: give one of %s", name, strings.Join(slices.Sorted(maps.Keys(r)), ", "))
		}
		o := empty()
		decoder := json.NewDecoder(bytes.NewReader(settings[name]))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(o); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := o.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if read[o.Kind()] != nil {
			return nil, fmt.Errorf("%s is a second operation of kind %s", name, o.Kind())
		}
		read[o.Kind()] = o
	}
	if (read[policy.Sign] != nil || read[policy.SignBatch] != nil) && read[policy.Issue] != nil {
		return nil, errors.New("sign and issue do not go together: a signature can be the one that a token is made with")
	}
	return read, nil
}

// Reveals finds a secret in a text, also in the usual encodings.
func Reveals(text, secret []byte) bool {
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

// Text is an input that has to be there.
func (u Use) Text(name string) (string, error) {
	value, isText := u.Input[name].(string)
	if !isText || value == "" {
		return "", fmt.Errorf("the request needs %s", name)
	}
	return value, nil
}

// PrivateKey reads the secret as an RSA or ECDSA key.
func (u Use) PrivateKey() (crypto.Signer, error) {
	block, _ := pem.Decode(u.Secret)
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

const largestAnswer = 1 << 20

// Send makes a request, and never follows a redirect: that could take the secret
// somewhere else.
func (u Use) Send(request *http.Request) (status int, answer []byte, err error) {
	client := *u.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	answer, err = io.ReadAll(io.LimitReader(response.Body, largestAnswer+1))
	if err == nil && len(answer) > largestAnswer {
		err = fmt.Errorf("the request was made with status %d, but the answer is larger than 1 MiB", response.StatusCode)
	}
	return response.StatusCode, answer, err
}
