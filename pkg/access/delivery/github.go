package delivery

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker/api"
)

const githubAPI = "https://api.github.com"

// App is an installation of a GitHub App, whose tokens roles give away.
type App struct {
	// ClientID is that of the App, or its App ID.
	ClientID string
	// InstallationID is where the App is installed.
	InstallationID int64
	// Key reads the App's private key in PEM, each time that it signs. Its error
	// must hold no secret.
	Key func() (string, error)
}

func (a App) validate() error {
	if a.ClientID == "" || a.InstallationID < 1 || a.Key == nil {
		return errors.New("it needs a client ID, an installation ID and a key")
	}
	return nil
}

func (d *Delivery) app(name string) (App, error) {
	app, found := d.Apps[name]
	if !found {
		return App{}, fmt.Errorf("the GitHub App %q is not one that this broker knows", name)
	}
	return app, nil
}

// github asks for a token of the role's repositories and permissions alone.
// GitHub ends it after an hour, and has none that is shorter.
func (d *Delivery) github(ctx context.Context, role access.GitHubApp) (*api.GitHub, time.Time, error) {
	none := time.Time{}
	app, err := d.app(role.Credential)
	if err != nil {
		return nil, none, err
	}
	// Without these GitHub would give everything that the App can do.
	if len(role.Repositories) == 0 || len(role.Permissions) == 0 {
		return nil, none, errors.New("the role names no repositories or no permissions")
	}
	assertion, err := app.assertion(time.Now())
	if err != nil {
		return nil, none, fmt.Errorf("the GitHub App %q: %w", role.Credential, err)
	}
	wish, err := json.Marshal(map[string]any{"repositories": role.Repositories, "permissions": role.Permissions})
	if err != nil {
		return nil, none, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, githubAPI+"/app/installations/"+strconv.FormatInt(app.InstallationID, 10)+"/access_tokens", bytes.NewReader(wish))
	if err != nil {
		return nil, none, err
	}
	for name, value := range map[string]string{"Authorization": "Bearer " + assertion, "Accept": "application/vnd.github+json", "Content-Type": "application/json",
		// GitHub refuses a request without one, and a Worker adds none.
		"User-Agent": "telltale"} {
		r.Header.Set(name, value)
	}
	client := http.Client{Transport: d.Transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	answer, err := client.Do(r)
	if err != nil {
		return nil, none, fmt.Errorf("ask GitHub for a token: %w", err)
	}
	defer func() { _ = answer.Body.Close() }()
	return githubToken(answer)
}

func (a App) assertion(now time.Time) (string, error) {
	text, err := a.Key()
	if err != nil {
		return "", err
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(text))
	if err != nil {
		return "", errors.New("its key is not an RSA private key in PEM")
	}
	// A minute back, for a clock that is ahead of GitHub's.
	return jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{Issuer: a.ClientID,
		IssuedAt: jwt.NewNumericDate(now.Add(-time.Minute)), ExpiresAt: jwt.NewNumericDate(now.Add(5 * time.Minute))}).SignedString(key)
}

func githubToken(answer *http.Response) (*api.GitHub, time.Time, error) {
	var told struct {
		Token   string    `json:"token"`
		Expires time.Time `json:"expires_at"`
		Message string    `json:"message"`
	}
	malformed := json.UnmarshalRead(io.LimitReader(answer.Body, maxAnswer), &told)
	switch {
	case answer.StatusCode != http.StatusCreated && told.Message != "":
		return nil, time.Time{}, fmt.Errorf("GitHub gave no token: it answered %d: %s", answer.StatusCode, told.Message)
	case answer.StatusCode != http.StatusCreated:
		return nil, time.Time{}, fmt.Errorf("GitHub gave no token: it answered %d", answer.StatusCode)
	case malformed != nil:
		return nil, time.Time{}, errors.New("the answer of GitHub is not JSON with a token")
	case told.Token == "" || told.Expires.IsZero():
		return nil, time.Time{}, errors.New("the answer of GitHub lacks a token or when it ends")
	}
	return &api.GitHub{Token: told.Token}, told.Expires, nil
}
