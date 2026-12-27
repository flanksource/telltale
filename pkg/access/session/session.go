// Package session is a person's sign-in to an access broker on this device: the
// key that identifies the device, and the tokens that work only with it.
package session

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"

	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/proof"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
)

const (
	// early is how long before its end a token is replaced, so that it does not
	// end on its way.
	early     = time.Minute
	maxAnswer = 64 << 10
)

// Options are where a session is kept.
type Options struct {
	Secrets Secrets
	// Lock is a file that one process holds while it refreshes: a refresh token
	// works once, and a second use of it ends the sign-in.
	Lock string
	// Transport is http.DefaultTransport, but for tests.
	Transport http.RoundTripper
}

// Session is the sign-in of this device, to one broker at a time.
type Session struct {
	Options
	http *http.Client
}

// New is the session that options keep.
func New(options Options) *Session {
	return &Session{Options: options, http: &http.Client{
		Transport: options.Transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// kept is all of it, in one secret, so that no part is ever of another sign-in.
type kept struct {
	Broker string `json:"broker"`
	// Key is in PKCS #8.
	Key     []byte    `json:"key"`
	Access  string    `json:"access"`
	Refresh string    `json:"refresh"`
	Expires time.Time `json:"expires"`
}

func (k *kept) key() (*ecdsa.PrivateKey, error) {
	parsed, err := x509.ParsePKCS8PrivateKey(k.Key)
	if err != nil {
		return nil, fmt.Errorf("read the key of this device: %w", err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("the key of this device is a %T, not an ECDSA key", parsed)
	}
	return key, nil
}

// load is nil before the first sign-in.
func (s *Session) load() (*kept, error) {
	data, err := s.Secrets.Load()
	if err != nil || data == nil {
		return nil, err
	}
	var k kept
	if err := json.Unmarshal(data, &k); err != nil {
		return nil, fmt.Errorf("read the sign-in of this device: %w", err)
	}
	return &k, nil
}

func (s *Session) save(k *kept) error {
	data, err := json.Marshal(k)
	if err != nil {
		return err
	}
	return s.Secrets.Save(data)
}

func (s *Session) locked(ctx context.Context, do func() error) (err error) {
	if err := os.MkdirAll(filepath.Dir(s.Lock), 0o700); err != nil {
		return fmt.Errorf("lock the sign-in of this device: %w", err)
	}
	lock := flock.New(s.Lock, flock.SetPermissions(0o600))
	if _, err := lock.TryLockContext(ctx, 50*time.Millisecond); err != nil {
		return fmt.Errorf("lock the sign-in of this device: %w", err)
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	return do()
}

// Broker is the address of the one that this device last signed in to, or empty.
func (s *Session) Broker(context.Context) (string, error) {
	k, err := s.load()
	if err != nil || k == nil {
		return "", err
	}
	return k.Broker, nil
}

// Client asks the broker as the person who signed in.
func (s *Session) Client(context.Context) (*api.Client, error) {
	k, err := s.load()
	if err != nil {
		return nil, err
	}
	if k == nil {
		return nil, fmt.Errorf("this device is not signed in: %w", api.ErrSignIn)
	}
	key, err := k.key()
	if err != nil {
		return nil, err
	}
	return &api.Client{Address: k.Broker, Key: key, HTTP: s.http, Token: func(ctx context.Context) (string, error) { return s.token(ctx, k.Broker, key) }}, nil
}

// token is one for a broker that lasts a while yet.
func (s *Session) token(ctx context.Context, broker string, key *ecdsa.PrivateKey) (token string, err error) {
	return token, s.locked(ctx, func() error {
		// Another command may have refreshed it, or signed in elsewhere.
		k, err := s.load()
		if err != nil {
			return err
		}
		if k == nil || k.Broker != broker {
			return errors.New("the sign-in of this device has changed: run the command again")
		}
		if time.Until(k.Expires) <= early {
			if err := s.exchange(ctx, k, key, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {k.Refresh}}); err != nil {
				return err
			}
			if err := s.save(k); err != nil {
				return err
			}
		}
		token = k.Access
		return nil
	})
}

// exchange gets tokens for a code or a refresh token.
func (s *Session) exchange(ctx context.Context, k *kept, key *ecdsa.PrivateKey, form url.Values) error {
	at := k.Broker + oauth.TokenPath
	form.Set("client_id", api.CommandLine(k.Broker).ID)
	made, err := proof.New(key, proof.Request{Method: http.MethodPost, URL: at}, time.Now())
	if err != nil {
		return err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, at, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set(proof.Header, made)
	answer, err := s.http.Do(r)
	if err != nil {
		return api.Unavailable(fmt.Errorf("ask the broker for a token: %w", err))
	}
	defer func() { _ = answer.Body.Close() }()
	var told struct {
		Access      string `json:"access_token"`
		Refresh     string `json:"refresh_token"`
		Type        string `json:"token_type"`
		Seconds     int64  `json:"expires_in"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	malformed := json.NewDecoder(io.LimitReader(answer.Body, maxAnswer)).Decode(&told)
	switch {
	case api.Temporary(answer.StatusCode):
		return api.Unavailable(fmt.Errorf("the broker gave no token: it answered %s", answer.Status))
	case told.Error == "invalid_grant":
		return fmt.Errorf("the broker ended this sign-in (%s: %q): %w", told.Error, told.Description, api.ErrSignIn)
	case told.Error != "":
		return fmt.Errorf("the broker gave no token: %q: %q", told.Error, told.Description)
	case answer.StatusCode != http.StatusOK:
		return fmt.Errorf("the broker gave no token: it answered %s", answer.Status)
	case malformed != nil:
		return fmt.Errorf("read the broker's token: %w", malformed)
	case !strings.EqualFold(told.Type, proof.Header):
		return fmt.Errorf("the broker's token is not bound to this device: its type is %q", told.Type)
	case told.Access == "" || told.Refresh == "" || told.Seconds <= 0:
		return errors.New("the broker's answer lacks a token or its lifetime")
	}
	k.Access, k.Refresh, k.Expires = told.Access, told.Refresh, time.Now().Add(time.Duration(told.Seconds)*time.Second)
	return nil
}
