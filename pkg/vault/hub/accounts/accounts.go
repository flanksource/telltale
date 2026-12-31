// Package accounts is the hub's page, where people sign up and have it run a vault. Clerk
// says who they are, and only opens the door: an account can start vaults and list them,
// and no ledger, app or signature knows it.
package accounts

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/wire"
)

// Settings are those of the Clerk app. The hub never needs its secret key.
type Settings struct {
	// SignUp opens the page. Without it the hub has neither the page nor accounts.
	SignUp bool `json:"signUp,omitempty"`
	// Issuer is the address of the app at Clerk, such as https://clerk.example.com.
	Issuer string `json:"issuer,omitempty"`
	// PublishableKey is the one that every visitor of the page gets.
	PublishableKey string `json:"publishableKey,omitempty"`
	// App is what iPhones can install from the page.
	App *App `json:"app,omitempty"`
}

// App is an iPhone app that is not from the App Store: a file, TestFlight or both.
type App wire.IPhoneApp

const testFlight = "https://testflight.apple.com/join/"

func (a *App) validate() error {
	if a == nil {
		return nil
	}
	if a.TestFlight != "" && (!strings.HasPrefix(a.TestFlight, testFlight) || a.TestFlight == testFlight) {
		return fmt.Errorf("accounts: app.testFlight must be a public link of TestFlight, such as %sabc, not %q", testFlight, a.TestFlight)
	}
	if a.URL == "" && a.TestFlight == "" {
		return errors.New("accounts: app needs url or testFlight")
	}
	if a.URL == "" {
		return nil
	}
	if u, err := url.Parse(a.URL); err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("accounts: app.url must be https, since an iPhone installs from nothing else, not %q", a.URL)
	}
	if a.Version == "" {
		return errors.New("accounts: app.version is required: that of the app at app.url, such as 0.1.1")
	}
	return nil
}

// Validate finds settings that cannot work.
func (s *Settings) Validate() error {
	u, err := url.Parse(s.Issuer)
	if err != nil || u.Scheme != "https" || u.Host == "" || "https://"+u.Host != s.Issuer {
		return fmt.Errorf("accounts: issuer must be https and a host alone, such as https://clerk.example.com, not %q", s.Issuer)
	}
	if strings.HasPrefix(s.PublishableKey, "sk_") {
		return errors.New("accounts: publishableKey has Clerk's secret key: take it out, make a new one at Clerk, and give the one that starts with pk_")
	}
	kind, encoded, _ := strings.Cut(strings.TrimPrefix(s.PublishableKey, "pk_"), "_")
	host, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(encoded, "="))
	if err != nil || kind != "test" && kind != "live" || !strings.HasSuffix(string(host), "$") {
		return errors.New("accounts: publishableKey is Clerk's, and starts with pk_test_ or pk_live_")
	}
	if of := strings.TrimSuffix(string(host), "$"); of != u.Host {
		return fmt.Errorf("accounts: publishableKey is of %s, and issuer is %s: both are of one Clerk app", of, s.Issuer)
	}
	return s.App.validate()
}

// Options are what the page and its accounts are made of.
type Options struct {
	Settings
	// URL is the hub's own address, which is the page's origin.
	URL string
	// Production is whether vaults can be for more than tests.
	Production bool
	// Page has the files of the page.
	Page fs.FS
	// Transport reaches Clerk for its keys.
	Transport http.RoundTripper
}

// Accounts answers the page.
type Accounts struct {
	hub      *hub.Hub
	options  Options
	sessions sessions
}

// New checks the settings and that the page is there. It does not reach Clerk.
func New(h *hub.Hub, options Options) (*Accounts, error) {
	if err := options.Validate(); err != nil {
		return nil, err
	}
	if _, err := fs.Stat(options.Page, document); err != nil {
		return nil, fmt.Errorf("accounts: this hub was built without its page, which `task web:build` makes: %w", err)
	}
	return &Accounts{hub: h, options: options, sessions: sessions{
		issuer: options.Issuer, page: options.URL,
		keys: identity.NewKeys(options.Issuer, options.Issuer+"/.well-known/jwks.json", options.Transport),
	}}, nil
}

// Register adds the page and what it asks for.
func (a *Accounts) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+wire.Account, a.hub.Answer(func(*http.Request, []byte) (any, error) {
		return wire.Page{PublishableKey: a.options.PublishableKey, Production: a.options.Production, App: (*wire.IPhoneApp)(a.options.App)}, nil
	}))
	mux.HandleFunc("GET "+wire.Account+"/vaults", a.answer(a.vaults))
	mux.HandleFunc("POST "+wire.Account+"/codes", a.answer(a.code))
	mux.HandleFunc("POST "+wire.Account+"/confirm", a.answer(a.mine(a.hub.Confirm)))
	mux.HandleFunc("POST "+wire.Account+"/discard", a.answer(a.mine(a.hub.Discard)))
	a.pages(mux)
}

// answer finds out whose request it is first. Nothing but the token says that, so
// another site can't have a browser ask for somebody.
func (a *Accounts) answer(do func(ctx context.Context, account string, body []byte) (any, error)) http.HandlerFunc {
	return a.hub.Answer(func(r *http.Request, body []byte) (any, error) {
		account, err := a.sessions.account(r)
		if err != nil {
			return nil, err
		}
		return do(r.Context(), account, body)
	})
}

func read[T any](body []byte) (value T, err error) {
	if err := json.Unmarshal(body, &value); err != nil {
		return value, &hub.Refusal{Status: http.StatusBadRequest, Reason: fmt.Errorf("that is not what the page sends: %w", err)}
	}
	return value, nil
}

func (a *Accounts) vaults(ctx context.Context, account string, _ []byte) (any, error) {
	all, err := a.hub.Vaults(ctx, account)
	list := make([]wire.Vault, 0, len(all))
	for _, v := range all {
		list = append(list, wire.Vault{Organization: v.Organization, Environment: v.Environment, State: string(v.State), Genesis: v.Genesis, Mark: v.Mark, At: v.At})
	}
	return list, err
}

func (a *Accounts) code(ctx context.Context, account string, body []byte) (any, error) {
	name, err := read[wire.Name](body)
	if err != nil {
		return nil, err
	}
	ticket, err := a.hub.Reserve(ctx, account, name.Organization, name.Environment)
	if err != nil {
		return nil, err
	}
	return wire.Code{Link: a.options.URL + wire.Start + "#" + ticket.Ticket, Seconds: int(time.Until(ticket.Until).Seconds())}, nil
}

func (a *Accounts) mine(do func(ctx context.Context, account, genesis string) error) func(context.Context, string, []byte) (any, error) {
	return func(ctx context.Context, account string, body []byte) (any, error) {
		one, err := read[wire.Mine](body)
		if err != nil {
			return nil, err
		}
		return nil, do(ctx, account, one.Genesis)
	}
}
