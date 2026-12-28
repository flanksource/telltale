package accesssetup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// CloudflareLogin has a person sign in to Cloudflare in their browser, for one command.
type CloudflareLogin struct {
	// Web is https://dash.cloudflare.com, but for tests.
	Web string
	// Listen is where the browser comes back to. Cloudflare compares the whole address
	// with that of the OAuth client, so the port is a fixed one.
	Listen    string
	Transport http.RoundTripper
	Browse    func(page string) error
	Tell      func(format string, args ...any)
}

// Permission is one of a token, by its name in Cloudflare, and the scope that a login
// needs to give it away.
type Permission struct{ Name, Scope string }

var notInScope = regexp.MustCompile(`[^a-z0-9]+`)

// ParsePermission reads "DNS Write", whose scope is dns.write, or "Pages Write=pages.write"
// where the scope has another name.
func ParsePermission(text string) (Permission, error) {
	name, scope, named := strings.Cut(text, "=")
	name, scope = strings.TrimSpace(name), strings.TrimSpace(scope)
	at := strings.LastIndex(name, " ")
	if at < 0 || (named && scope == "") || strings.ContainsAny(scope, " \t") {
		return Permission{}, fmt.Errorf(`the permission %q is not as in "DNS Write" or "<name>=<scope>"`, text)
	}
	if !named {
		scope = strings.Trim(notInScope.ReplaceAllString(strings.ToLower(name[:at]), "-"), "-") + "." + strings.ToLower(name[at+1:])
	}
	return Permission{Name: name, Scope: scope}, nil
}

// SignIn gives an access token for the scopes, and what ends it. End it in any case:
// the token can make others.
func (l CloudflareLogin) SignIn(ctx context.Context, client string, scopes []string) (token string, end func(), err error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", l.Listen)
	if err != nil {
		return "", nil, fmt.Errorf("wait for Cloudflare's answer at %s: %w", l.Listen, err)
	}
	config := oauth2.Config{
		ClientID: client, Scopes: scopes,
		RedirectURL: "http://localhost:" + strconv.Itoa(listener.Addr().(*net.TCPAddr).Port) + "/callback",
		Endpoint:    oauth2.Endpoint{AuthURL: l.Web + "/oauth2/auth", TokenURL: l.Web + "/oauth2/token", AuthStyle: oauth2.AuthStyleInParams},
	}
	state, verifier, answers := rand.Text(), oauth2.GenerateVerifier(), make(chan url.Values, 1)
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: callback(state, answers)}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()

	page := config.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier))
	l.Tell("Sign in to Cloudflare in your browser. If none opens, go to:\n\n%s\n", page)
	if err := l.Browse(page); err != nil {
		l.Tell("Your browser could not be opened: %v", err)
	}
	var answer url.Values
	select {
	case <-ctx.Done():
		return "", nil, fmt.Errorf("wait for the login at Cloudflare: %w", context.Cause(ctx))
	case answer = <-answers:
	}
	switch problem := answer.Get("error"); {
	case problem == "invalid_scope":
		return "", nil, fmt.Errorf(`cloudflare refuses the login: %s Add the scope to the OAuth client %s in Cloudflare, or name the right one with --permission "<name>=<scope>"`, answer.Get("error_description"), client)
	case problem != "":
		return "", nil, fmt.Errorf("cloudflare refuses the login: %s: %s", problem, answer.Get("error_description"))
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Transport: l.Transport, Timeout: 30 * time.Second})
	made, err := config.Exchange(ctx, answer.Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		return "", nil, fmt.Errorf("finish the login at Cloudflare: %w", err)
	}
	return made.AccessToken, func() {
		if err := l.revoke(ctx, client, made.AccessToken); err != nil {
			l.Tell("The login at Cloudflare could not be ended, and works until it expires: %v", err)
		}
	}, nil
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
		if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 || (query.Get("code") == "") == (query.Get("error") == "") {
			http.Error(w, "This is not the answer that telltale is waiting for.", http.StatusBadRequest)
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

// revoke also works when the command was stopped.
func (l CloudflareLogin) revoke(ctx context.Context, client, token string) error {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stop()
	form := url.Values{"client_id": {client}, "token": {token}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, l.Web+"/oauth2/revoke", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := (&http.Client{Transport: l.Transport}).Do(request)
	if err != nil {
		return err
	}
	if err := response.Body.Close(); err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return errors.New(response.Status)
	}
	return nil
}
