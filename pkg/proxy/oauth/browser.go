// Copyright (c) 2026 Flanksource Inc
//
// Copied from flanksource/mission-control auth/oidc/transaction_cookie.go at
// 3cc3f641c5d7a41b85439d90e16e779fca30b66e. Carry security fixes both ways.

package oauth

// This file binds an authorization request to the browser that started it. The
// request's ID travels in URLs, which an attacker controls. Completing a request
// from its ID and a sign-in upstream alone would let someone trick a person into
// completing the attacker's request (login CSRF).
//
// So the browser gets a short-lived, HMAC-signed cookie as the request is
// created. Every later step must present the cookie that holds the same ID. It
// is HttpOnly, SameSite=Lax and one for each request.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

const signInTTL = 10 * time.Minute

var (
	ErrNotStarted    = errors.New("this browser did not start the sign-in")
	errCookieInvalid = errors.New("the sign-in cookie is not valid")
)

// Browser signs and checks the cookies.
type Browser struct {
	key    [32]byte
	secure bool
	ttl    time.Duration
}

type transactionCookiePayload struct {
	AuthRequestID string `json:"auth_request_id"`
	IssuedAt      int64  `json:"iat"`
	ExpiresAt     int64  `json:"exp"`
}

// NewBrowser uses a key that signs nothing else.
func NewBrowser(key [32]byte, issuerURL string) *Browser {
	return &Browser{
		key:    key,
		secure: strings.HasPrefix(strings.ToLower(issuerURL), "https://"),
		ttl:    signInTTL,
	}
}

// Started returns an error unless this browser started the request.
func (m *Browser) Started(r *http.Request, authRequestID string) error {
	cookie, err := r.Cookie(m.cookieName(authRequestID))
	if err != nil || cookie.Value == "" {
		return ErrNotStarted
	}

	payload, err := m.parse(cookie.Value)
	if err != nil {
		return err
	}
	if payload.AuthRequestID != authRequestID {
		return errCookieInvalid
	}
	if time.Now().Unix() >= payload.ExpiresAt {
		return errCookieInvalid
	}
	return nil
}

// Start marks this browser as the one that started the request.
func (m *Browser) Start(w http.ResponseWriter, authRequestID string) error {
	token, err := m.sign(authRequestID)
	if err != nil {
		return err
	}

	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName(authRequestID),
		Value:    token,
		Path:     "/",
		MaxAge:   int(m.ttl.Seconds()),
		Expires:  time.Now().Add(m.ttl),
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

// Finish forgets the request once it is done.
func (m *Browser) Finish(w http.ResponseWriter, authRequestID string) {
	http.SetCookie(w, &http.Cookie{
		Name:     m.cookieName(authRequestID),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (m *Browser) sign(authRequestID string) (string, error) {
	now := time.Now()
	payload := transactionCookiePayload{
		AuthRequestID: authRequestID,
		IssuedAt:      now.Unix(),
		ExpiresAt:     now.Add(m.ttl).Unix(),
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	encodedPayload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	sig := m.signature(encodedPayload)
	return encodedPayload + "." + sig, nil
}

func (m *Browser) parse(token string) (*transactionCookiePayload, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, errCookieInvalid
	}

	expectedSig := m.signature(parts[0])
	if !hmac.Equal([]byte(expectedSig), []byte(parts[1])) {
		return nil, errCookieInvalid
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, errCookieInvalid
	}

	var payload transactionCookiePayload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		return nil, errCookieInvalid
	}
	if payload.AuthRequestID == "" || payload.ExpiresAt == 0 {
		return nil, errCookieInvalid
	}
	return &payload, nil
}

func (m *Browser) signature(encodedPayload string) string {
	mac := hmac.New(sha256.New, m.key[:])
	_, _ = mac.Write([]byte(encodedPayload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (m *Browser) cookieName(authRequestID string) string {
	prefix := "telltale_signin_"
	if m.secure {
		prefix = "__Host-telltale_signin_"
	}
	sum := sha256.Sum256([]byte(authRequestID))
	return prefix + base64.RawURLEncoding.EncodeToString(sum[:])[:22]
}
