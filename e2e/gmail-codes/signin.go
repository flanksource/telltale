package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault/operation/oauth"
)

const (
	readMail = "https://www.googleapis.com/auth/gmail.readonly"
	patience = 10 * time.Minute
)

// app is a Desktop app client, as the Google Cloud console downloads it.
type app struct {
	ID       string `json:"client_id"`
	Secret   string `json:"client_secret"`
	AuthURL  string `json:"auth_uri"`
	TokenURL string `json:"token_uri"`
}

func readApp(path string) (*app, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Installed *app `json:"installed"`
	}
	if err := json.Unmarshal(text, &file); err != nil {
		return nil, fmt.Errorf("%s is not the JSON of a Google client", path)
	}
	if file.Installed == nil {
		return nil, fmt.Errorf("%s is not of a Desktop app: make a client of that type", path)
	}
	for name, address := range map[string]string{"auth_uri": file.Installed.AuthURL, "token_uri": file.Installed.TokenURL} {
		if parsed, err := url.Parse(address); err != nil || parsed.Scheme != "https" || parsed.Host == "" {
			return nil, fmt.Errorf("%s needs an https %s", path, name)
		}
	}
	if file.Installed.ID == "" || file.Installed.Secret == "" {
		return nil, fmt.Errorf("%s needs a client_id and a client_secret", path)
	}
	return file.Installed, nil
}

// signIn has a person sign in to a at the page that show gives them.
func (a *app) signIn(ctx context.Context, show func(page string)) (*oauth.Login, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, patience, errors.New("nobody signed in for ten minutes"))
	defer cancel()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("wait for the browser: %w", err)
	}
	redirect := "http://" + listener.Addr().String() + "/callback"
	state, verifier := rand.Text(), rand.Text()+rand.Text()
	answers := make(chan url.Values, 1)
	server := &http.Server{Handler: callback(state, answers), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(listener) }()
	defer func() {
		// Lets the page reach the browser.
		ending, done := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer done()
		if server.Shutdown(ending) != nil {
			_ = server.Close()
		}
	}()
	challenge := sha256.Sum256([]byte(verifier))
	page, err := url.Parse(a.AuthURL)
	if err != nil {
		return nil, err
	}
	page.RawQuery = url.Values{
		"response_type": {"code"}, "client_id": {a.ID}, "redirect_uri": {redirect}, "scope": {readMail}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"},
		// Google gives a refresh token for offline access, and a second one only after consent.
		"access_type": {"offline"}, "prompt": {"consent"},
	}.Encode()
	show(page.String())
	var answer url.Values
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("sign in: %w", context.Cause(ctx))
	case answer = <-answers:
	}
	if refused := answer.Get("error"); refused != "" {
		return nil, fmt.Errorf("the sign-in was refused: %q", refused)
	}
	if answer.Get("code") == "" {
		return nil, errors.New("the sign-in was answered without a code")
	}
	return a.exchange(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {answer.Get("code")}, "redirect_uri": {redirect}, "code_verifier": {verifier}, "client_id": {a.ID}, "client_secret": {a.Secret}})
}

// callback takes the browser back. Any page can call it, so only a request with the
// state counts, and only the first.
func callback(state string, answers chan<- url.Values) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		query := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 {
			http.Error(w, "This is not the sign-in that is being waited for.", http.StatusBadRequest)
			return
		}
		select {
		case answers <- query:
		default:
		}
		_, _ = fmt.Fprintln(w, "Go back to your terminal. You can close this page.")
	})
	return mux
}

// exchange never has Google's own words in an error: they could repeat a code or token.
func (a *app) exchange(ctx context.Context, form url.Values) (*oauth.Login, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, a.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("get the login: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	var given struct {
		RefreshToken string `json:"refresh_token"`
		Scope        string `json:"scope"`
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&given)
	switch {
	case response.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("Google does not give the login: status %d", response.StatusCode) //nolint:staticcheck // a name
	case err != nil:
		return nil, errors.New("the answer of Google cannot be read")
	case !slices.Contains(strings.Fields(given.Scope), readMail):
		return nil, errors.New("reading mail was not allowed: sign in again, and tick that box")
	case given.RefreshToken == "":
		return nil, errors.New("the answer of Google has no refresh token")
	}
	return &oauth.Login{TokenURL: a.TokenURL, Client: oauth.Client{ID: a.ID, Secret: a.Secret}, RefreshToken: given.RefreshToken, Scopes: []string{readMail}}, nil
}
