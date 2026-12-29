package github

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

const (
	// every is how far apart notes begin, and lasts is the longest that GitHub takes.
	// So there are always two, and clocks can differ.
	every = 5 * time.Minute
	lasts = 10 * time.Minute
	// margin is how far from its beginning and its end a note is used.
	margin = time.Minute
)

// Note says that whoever has it signed is the app, for a few minutes. It is a JSON Web
// Token without its signature, and the same for everybody who makes it for one time.
type Note struct {
	From time.Time
	text string
}

// Digest is what is signed.
func (n Note) Digest() [sha256.Size]byte { return sha256.Sum256([]byte(n.text)) }

func note(app policy.GitHub, from time.Time) (Note, error) {
	text, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": app.AppID, "iat": from.Unix(), "exp": from.Add(lasts).Unix()}).SigningString()
	return Note{From: from, text: text}, err
}

// Notes are those that are good at some time between now and the end.
func Notes(app policy.GitHub, now, end time.Time) (notes []Note, err error) {
	for from := now.Truncate(every).Add(-every); from.Before(end); from = from.Add(every) {
		made, err := note(app, from)
		if err != nil {
			return nil, err
		}
		notes = append(notes, made)
	}
	if len(notes) == 0 {
		return nil, errors.New("there is no time left to sign for")
	}
	return notes, nil
}

// Usable are the notes that GitHub takes now, the latest first.
func Usable(app policy.GitHub, now time.Time) (notes []Note, err error) {
	for from := now.Add(-margin).Truncate(every); now.Before(from.Add(lasts - margin)); from = from.Add(-every) {
		made, err := note(app, from)
		if err != nil {
			return nil, err
		}
		notes = append(notes, made)
	}
	return notes, nil
}

// Signed gets a token for a note that somebody else signed. It needs no secret.
func (o *Operation) Signed(ctx context.Context, use operation.Use, note Note, signature []byte) (any, error) {
	repository, err := use.Text("repository")
	if err != nil {
		return nil, err
	}
	return o.exchange(ctx, use, repository, note.text+"."+base64.RawURLEncoding.EncodeToString(signature))
}
