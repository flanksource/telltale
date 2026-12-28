package notify

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/flanksource/commons-db/secret/keeper"
	"github.com/golang-jwt/jwt/v5"
)

// ErrGone is when nothing will ever answer at an address again.
var ErrGone = errors.New("nothing is there any more")

// Sender tells one address of an event.
type Sender interface {
	Send(ctx context.Context, address string, e Event) error
}

var token = regexp.MustCompile(`^([0-9a-f]{64,200})?$`)

// IsToken reports whether that can be one that Apple gave an app. None is one too,
// for an app that wants no more.
func IsToken(text string) bool { return token.MatchString(text) }

// Webhook posts what chat services show.
type Webhook struct{ Client *http.Client }

func (w Webhook) Send(ctx context.Context, address string, e Event) error {
	return post(ctx, w.Client, address, map[string]string{"text": Texts[e.Kind], "event": string(e.Kind), "id": e.ID}, nil)
}

func post(ctx context.Context, client *http.Client, address string, body any, header http.Header) error {
	text, err := json.Marshal(body)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(text))
	if err != nil {
		return err
	}
	for name, values := range header {
		request.Header[name] = values
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	said, err := io.ReadAll(io.LimitReader(response.Body, 512))
	switch {
	case err != nil:
		return err
	case response.StatusCode == http.StatusGone:
		return ErrGone
	case response.StatusCode/100 != 2:
		return fmt.Errorf("status %d: %s", response.StatusCode, bytes.TrimSpace(said))
	}
	return nil
}

const (
	// Audience is who a token for Apple is for, as TokenRequest needs it said. Apple's
	// tokens leave it out.
	Audience = "https://api.push.apple.com"
	// Apple refuses a token that is over an hour old, and too many new ones.
	tokenLasts = 45 * time.Minute
)

// APNs reaches the apps of iPhones and Macs through Apple. Tokens come from
// elsewhere, so that a hub on the internet need not have Apple's key.
type APNs struct {
	Client *http.Client
	// URL is Apple's, or that of its sandbox.
	URL string
	// Topic is the bundle ID of the app.
	Topic  string
	Tokens keeper.TokenIssuer
	Now    func() time.Time

	mu    sync.Mutex
	token string
	until time.Time
}

func (a *APNs) bearer(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	if a.token != "" && now().Before(a.until) {
		return a.token, nil
	}
	issued, err := a.Tokens.Issue(ctx, keeper.TokenRequest{Audience: Audience, Lifetime: time.Hour})
	if err != nil {
		return "", fmt.Errorf("a token for Apple: %w", err)
	}
	a.token, a.until = issued.Value, now().Add(tokenLasts)
	if issued.ExpiresAt.Before(a.until) {
		a.until = issued.ExpiresAt
	}
	return a.token, nil
}

// Send shows a text, and gives the app what it is about.
func (a *APNs) Send(ctx context.Context, address string, e Event) error {
	bearer, err := a.bearer(ctx)
	if err != nil {
		return err
	}
	body := map[string]any{"aps": map[string]any{"alert": map[string]string{"title": "Telltale vault", "body": Texts[e.Kind]}, "sound": "default"}, "event": e.Kind, "id": e.ID}
	header := http.Header{}
	header.Set("Authorization", "bearer "+bearer)
	header.Set("Apns-Topic", a.Topic)
	header.Set("Apns-Push-Type", "alert")
	header.Set("Apns-Priority", "10")
	return post(ctx, a.Client, strings.TrimSuffix(a.URL, "/")+"/3/device/"+address, body, header)
}

// KeyFile makes Apple's tokens from the .p8 file that Apple gave.
type KeyFile struct {
	File string `json:"file"`
	// KeyID and TeamID are Apple's names of the key, and of who has it.
	KeyID  string `json:"keyID"`
	TeamID string `json:"teamID"`
}

func (k KeyFile) Validate() error {
	if k.File == "" || k.KeyID == "" || k.TeamID == "" {
		return errors.New("Apple's key needs file, keyID and teamID") //nolint:staticcheck // Apple is a name.
	}
	return nil
}

// Issue refuses what Apple's tokens have no place for.
func (k KeyFile) Issue(_ context.Context, r keeper.TokenRequest) (*keeper.Token, error) {
	if r.Audience != Audience || r.Subject != "" || len(r.Claims) > 0 {
		return nil, errors.New("this key signs only tokens for Apple's push service")
	}
	data, err := os.ReadFile(k.File)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("%s has no key in PEM", k.File)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", k.File, err)
	}
	key, ok := parsed.(*ecdsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%s has a %T, not a P-256 key", k.File, parsed)
	}
	now := time.Now()
	t := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{"iss": k.TeamID, "iat": now.Unix()})
	t.Header["kid"] = k.KeyID
	signed, err := t.SignedString(key)
	return &keeper.Token{Value: signed, ExpiresAt: now.Add(time.Hour)}, err
}
