package session

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/proof"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
)

// signInLifetime is how long the broker keeps a sign-in that is under way.
const signInLifetime = 10 * time.Minute

// Login signs this device in to the broker at address. browse shows the person
// a page, and returns without waiting for them.
func (s *Session) Login(ctx context.Context, address string, browse func(page string) error) error {
	if err := api.CheckAddress(address); err != nil {
		return err
	}
	k, key, err := s.device()
	if err != nil {
		return err
	}
	k.Broker = address
	device, err := proof.Device(&key.PublicKey)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeoutCause(ctx, signInLifetime, errors.New("nobody signed in for ten minutes"))
	defer cancel()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("wait for the browser: %w", err)
	}
	redirect := "http://" + listener.Addr().String() + api.CallbackPath
	state, verifier := rand.Text(), rand.Text()+rand.Text()
	challenge := sha256.Sum256([]byte(verifier))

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
	if err := browse(address + oauth.AuthorizationPath + "?" + url.Values{
		"response_type": {"code"}, "client_id": {api.CommandLine(address).ID}, "redirect_uri": {redirect}, "resource": {address + api.Path}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"}, "dpop_jkt": {device},
	}.Encode()); err != nil {
		return err
	}
	var answer url.Values
	select {
	case <-ctx.Done():
		return fmt.Errorf("sign in: %w", context.Cause(ctx))
	case answer = <-answers:
	}
	switch {
	case answer.Get("iss") != address:
		return fmt.Errorf("the sign-in was answered by another server, %q", answer.Get("iss"))
	case answer.Get("error") != "":
		return fmt.Errorf("the sign-in was refused: %q: %q", answer.Get("error"), answer.Get("error_description"))
	case answer.Get("code") == "":
		return errors.New("the sign-in was answered without a code")
	}
	if err := s.exchange(ctx, k, key, url.Values{"grant_type": {"authorization_code"}, "code": {answer.Get("code")}, "redirect_uri": {redirect}, "code_verifier": {verifier}}); err != nil {
		return err
	}
	return s.locked(ctx, func() error { return s.save(k) })
}

// device is a sign-in to come, with the key that this device has or a new one.
func (s *Session) device() (*kept, *ecdsa.PrivateKey, error) {
	k, err := s.load()
	if err != nil {
		return nil, nil, err
	}
	if k != nil {
		key, err := k.key()
		return &kept{Key: k.Key}, key, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(key)
	return &kept{Key: encoded}, key, err
}

// callback takes the browser back. Any page can call it, so only a request with
// the state counts, and only the first.
func callback(state string, answers chan<- url.Values) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+api.CallbackPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		query := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 {
			http.Error(w, "This is not the sign-in that telltale is waiting for.", http.StatusBadRequest)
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
