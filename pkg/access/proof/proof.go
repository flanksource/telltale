// Package proof shows that a request comes from the device that holds a key: the
// DPoP proofs of RFC 9449. A proof is for one request with one token, once.
package proof

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// Header is where a request has its proof.
	Header = "DPoP"
	// Leeway is how far the clock of a device may be off, and so how long a
	// proof has to be remembered.
	Leeway = 2 * time.Minute

	kind    = "dpop+jwt"
	maxSize = 4 << 10
)

// Request is what a proof is for. URL has no query. Token is empty only where a
// request brings none, as when a client asks for its first.
type Request struct {
	Method string
	URL    string
	Token  string
}

// Proof is one that holds up. Whoever checks it must refuse an ID of the same
// Device that it has seen, until Expires.
type Proof struct {
	Device  string
	ID      string
	Expires time.Time
}

// New proves a request with the key of this device.
func New(key *ecdsa.PrivateKey, request Request, now time.Time) (string, error) {
	x, y, err := coordinates(&key.PublicKey)
	if err != nil {
		return "", err
	}
	claims := jwt.MapClaims{"jti": rand.Text(), "htm": request.Method, "htu": request.URL, "iat": now.Unix()}
	if request.Token != "" {
		claims["ath"] = hash(request.Token)
	}
	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	token.Header["typ"] = kind
	token.Header["jwk"] = map[string]string{"kty": "EC", "crv": "P-256", "x": x, "y": y}
	return token.SignedString(key)
}

// Device is what identifies a key: its thumbprint (RFC 7638).
func Device(key *ecdsa.PublicKey) (string, error) {
	x, y, err := coordinates(key)
	if err != nil {
		return "", err
	}
	return hash(fmt.Sprintf(`{"crv":"P-256","kty":"EC","x":"%s","y":"%s"}`, x, y)), nil
}

// Check reads the proofs that a request brings, of which there must be one.
func Check(proofs []string, request Request, now time.Time) (*Proof, error) {
	if len(proofs) != 1 || len(proofs[0]) > maxSize {
		return nil, errors.New("the request needs one proof of its device")
	}
	var key *ecdsa.PublicKey
	claims := jwt.MapClaims{}
	parser := jwt.NewParser(jwt.WithValidMethods([]string{"ES256"}), jwt.WithoutClaimsValidation())
	if _, err := parser.ParseWithClaims(proofs[0], claims, func(token *jwt.Token) (any, error) {
		if token.Header["typ"] != kind {
			return nil, errors.New("it is another kind of token")
		}
		var err error
		key, err = read(token.Header["jwk"])
		return key, err
	}); err != nil {
		return nil, fmt.Errorf("the proof of the device: %w", err)
	}
	id, _ := claims["jti"].(string)
	issued, err := claims.GetIssuedAt()
	switch {
	case id == "" || len(id) > 128:
		return nil, errors.New("the proof of the device needs an ID")
	case claims["htm"] != request.Method || claims["htu"] != request.URL:
		return nil, errors.New("the proof of the device is for another request")
	case request.Token == "" && claims["ath"] != nil, request.Token != "" && claims["ath"] != hash(request.Token):
		return nil, errors.New("the proof of the device is for another token")
	case err != nil || issued == nil || issued.Before(now.Add(-Leeway)) || issued.After(now.Add(Leeway)):
		return nil, errors.New("the proof of the device is from another time: check its clock")
	}
	device, err := Device(key)
	if err != nil {
		return nil, err
	}
	return &Proof{Device: device, ID: id, Expires: issued.Add(Leeway)}, nil
}

func read(header any) (*ecdsa.PublicKey, error) {
	jwk, _ := header.(map[string]any)
	if _, private := jwk["d"]; private || jwk["kty"] != "EC" || jwk["crv"] != "P-256" {
		return nil, errors.New("it needs a public P-256 key")
	}
	point := []byte{4}
	for _, name := range []string{"x", "y"} {
		text, _ := jwk[name].(string)
		part, err := base64.RawURLEncoding.Strict().DecodeString(text)
		if err != nil || len(part) != 32 {
			return nil, errors.New("its key is malformed")
		}
		point = slices.Concat(point, part)
	}
	return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
}

func coordinates(key *ecdsa.PublicKey) (x, y string, err error) {
	if key.Curve != elliptic.P256() {
		return "", "", errors.New("the key of a device must be P-256")
	}
	point, err := key.Bytes()
	if err != nil {
		return "", "", err
	}
	return base64.RawURLEncoding.EncodeToString(point[1:33]), base64.RawURLEncoding.EncodeToString(point[33:]), nil
}

func hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
