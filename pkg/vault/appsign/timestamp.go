package appsign

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"time"
)

// AppleTimestamps is the server that codesign asks.
const AppleTimestamps = "http://timestamp.apple.com/ts01"

type messageImprint struct {
	Algorithm pkix.AlgorithmIdentifier
	Digest    []byte
}

type timestampRequest struct {
	Version      int
	Imprint      messageImprint
	Nonce        *big.Int
	Certificates bool
}

type timestampResponse struct {
	Status struct {
		Status int
		Rest   asn1.RawValue `asn1:"optional"`
		Failed asn1.RawValue `asn1:"optional"`
	}
	Token asn1.RawValue `asn1:"optional"`
}

type timestampInfo struct {
	Version  int
	Policy   asn1.ObjectIdentifier
	Imprint  messageImprint
	Serial   *big.Int
	At       time.Time `asn1:"generalized"`
	Accuracy struct {
		Seconds int `asn1:"optional"`
		Millis  int `asn1:"optional,tag:0"`
		Micros  int `asn1:"optional,tag:1"`
	} `asn1:"optional"`
	Ordering bool     `asn1:"optional"`
	Nonce    *big.Int `asn1:"optional"`
}

// StampWith asks a server of RFC 3161. It gets a digest of the signature, and nothing
// about the app.
func StampWith(client *http.Client, url string) Stamp {
	return func(ctx context.Context, signature []byte) ([]byte, error) {
		digest := sha256.Sum256(signature)
		nonce, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 64))
		if err != nil {
			return nil, err
		}
		body, err := asn1.Marshal(timestampRequest{Version: 1, Imprint: messageImprint{algorithmSHA256, digest[:]}, Nonce: nonce, Certificates: true})
		if err != nil {
			return nil, err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		request.Header.Set("Content-Type", "application/timestamp-query")
		response, err := client.Do(request)
		if err != nil {
			return nil, fmt.Errorf("ask for the time: %w", err)
		}
		defer func() { _ = response.Body.Close() }()
		answer, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if err != nil {
			return nil, err
		}
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("ask for the time: %s", response.Status)
		}
		return readToken(answer, digest[:], nonce)
	}
}

// readToken takes a token that is about this digest and request. It does not check who
// signed it: codesign and Apple do.
func readToken(answer, digest []byte, nonce *big.Int) ([]byte, error) {
	var response timestampResponse
	if _, err := asn1.Unmarshal(answer, &response); err != nil {
		return nil, fmt.Errorf("the timestamp cannot be read: %w", err)
	}
	if response.Status.Status > 1 || len(response.Token.FullBytes) == 0 {
		return nil, fmt.Errorf("the server gave no timestamp, with status %d", response.Status.Status)
	}
	var token struct {
		Type asn1.ObjectIdentifier
		Data struct {
			Version    int
			Algorithms asn1.RawValue
			Content    struct {
				Type asn1.ObjectIdentifier
				Info []byte `asn1:"explicit,tag:0"`
			}
		} `asn1:"explicit,tag:0"`
	}
	if _, err := asn1.Unmarshal(response.Token.FullBytes, &token); err != nil {
		return nil, fmt.Errorf("the timestamp cannot be read: %w", err)
	}
	var info timestampInfo
	if _, err := asn1.Unmarshal(token.Data.Content.Info, &info); err != nil {
		return nil, fmt.Errorf("the timestamp cannot be read: %w", err)
	}
	if !bytes.Equal(info.Imprint.Digest, digest) || info.Nonce == nil || info.Nonce.Cmp(nonce) != 0 {
		return nil, errors.New("the timestamp is of something else")
	}
	return response.Token.FullBytes, nil
}
