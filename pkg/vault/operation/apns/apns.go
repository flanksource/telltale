// Package apns issues the tokens that Apple's push service takes, with the key of
// a developer account.
package apns

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"errors"
	"regexp"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

const (
	// lifetime is how long Apple takes a token.
	lifetime = time.Hour
	// fresh is for how long everybody gets the same one. Apple refuses an account
	// that makes them more often than every 20 minutes.
	fresh = 30 * time.Minute
)

// Operation is a key of Apple's, and whose it is.
type Operation struct {
	KeyID  string `json:"keyId"`
	TeamID string `json:"teamId"`

	mu    sync.Mutex
	key   [sha256.Size]byte
	made  time.Time
	token *operation.Token
}

var id = regexp.MustCompile(`^[A-Z0-9]{10}$`)

func (o *Operation) Validate() error {
	if !id.MatchString(o.KeyID) || !id.MatchString(o.TeamID) {
		return errors.New("it needs a keyId and a teamId, each with 10 capital letters and digits")
	}
	return nil
}

func (o *Operation) Kind() policy.OperationKind { return policy.Issue }

// Do gives everybody one token, which lasts for half an hour at least.
func (o *Operation) Do(_ context.Context, use operation.Use) (any, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := use.Now()
	key := sha256.Sum256(use.Secret)
	if o.token != nil && o.key == key && !now.Before(o.made) && now.Sub(o.made) < fresh {
		given := *o.token
		return &given, nil
	}
	private, err := use.PrivateKey()
	if err != nil {
		return nil, err
	}
	if signer, ok := private.(*ecdsa.PrivateKey); !ok || signer.Curve != elliptic.P256() {
		return nil, errors.New("the secret is not a key of Apple's, which is ECDSA on P-256")
	}
	token := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{"iss": o.TeamID, "iat": now.Unix()})
	token.Header["kid"] = o.KeyID
	text, err := token.SignedString(private)
	if err != nil {
		return nil, err
	}
	o.key, o.made, o.token = key, now, &operation.Token{Token: text, ExpiresAt: now.Add(lifetime).Truncate(time.Second)}
	given := *o.token
	return &given, nil
}
