// Package api is the access broker over HTTP, and its client. A person brings
// the token of their sign-in and a proof of their device with each request, and
// a workload the token that its platform signed.
//
// There is no route to confirm or approve a grant: those need passkeys.
package api

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/proof"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

// Audience is the name of the broker's API to the sign-in server, whose tokens
// for it are for Address + Path.
const (
	Audience = "access"
	Path     = "/" + Audience
)

const (
	maxBody    = 16 << 10
	maxMinutes = 1 << 20
)

// Wish is a request for a role. Without Access it is the role's default.
type Wish struct {
	Policy  string            `json:"policy"`
	Role    string            `json:"role"`
	Reason  string            `json:"reason,omitempty"`
	Minutes int64             `json:"minutes"`
	Access  credential.Access `json:"access,omitempty"`
}

// Grant is a grant as its holder sees it.
type Grant struct {
	ID       string            `json:"id" pretty:"label=ID"`
	Policy   string            `json:"policy" pretty:"label=Policy"`
	Role     string            `json:"role" pretty:"label=Role"`
	State    broker.State      `json:"state" pretty:"label=State"`
	Access   credential.Access `json:"access,omitempty" pretty:"label=Access"`
	Reason   string            `json:"reason,omitempty" pretty:"label=Reason"`
	Minutes  int64             `json:"minutes" pretty:"hide"`
	Ends     time.Time         `json:"ends" pretty:"label=Ends"`
	Confirms bool              `json:"confirms,omitempty" pretty:"hide"`
	Approves bool              `json:"approves,omitempty" pretty:"hide"`
	// ThisDevice is whether it is for the device that asks, and Changed whether its
	// role is no longer what was asked for. It gives a credential only to its own
	// device, and none once its role has changed.
	ThisDevice bool `json:"thisDevice" pretty:"label=Here"`
	Changed    bool `json:"changed" pretty:"label=Changed"`
	// Opens is whether the broker gives something to use it with. It is nil from
	// v0.0.41 and before, which had only install.
	Opens *bool `json:"opens" pretty:"hide"`
}

func (s *server) show(ctx context.Context, by who, g *broker.Grant) (Grant, error) {
	matches, opens, err := s.Broker.Usable(ctx, g)
	return Grant{Opens: &opens, ThisDevice: g.Device == by.device, Changed: !matches, ID: g.ID, Policy: g.Policy, Role: g.Role, State: g.State, Access: g.Access, Reason: g.Reason, Minutes: int64(g.Duration / time.Minute), Ends: g.Ends.UTC(),
		Confirms: g.Confirms && !g.Confirmed, Approves: g.Approves && !g.Approved}, err
}

// Problem is every answer that is not a success.
type Problem struct {
	Message string `json:"error"`
}

// Entry is one line of the log. It never holds a token.
type Entry struct {
	Event  string `json:"event"`
	Issuer string `json:"issuer,omitempty"`
	Sub    string `json:"sub,omitempty"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Status int    `json:"status"`
	Reason string `json:"reason,omitempty"`
	// Role and Grant are those of an exchange, whose path does not say them.
	Role  string `json:"role,omitempty"`
	Grant string `json:"grant,omitempty"`
}

// Options are what the API is made of.
type Options struct {
	Broker *broker.Broker
	// Address is the broker's own, such as https://broker.example.com. Proofs are
	// for it, whatever host a request names.
	Address string
	// Verify is who a token for Audience speaks for, and for a person the device
	// that they signed in with. Without one, a person is refused. Its error must be
	// ErrUnavailable where it could not find out: any other says that the token is
	// not good.
	Verify func(ctx context.Context, token string) (caller *identity.Caller, device string, err error)
	// Deliver makes the credential of a grant that is in use. The caller is told
	// its errors, so they must hold no secret.
	Deliver func(ctx context.Context, caller *identity.Caller, lease *broker.Lease) (*credential.Issued, error)
	// Challenge is the WWW-Authenticate header that leads a client to sign in.
	Challenge string
	Log       func(Entry)
}

type server struct{ Options }

// CheckAddress refuses what cannot be the address of a broker.
func CheckAddress(address string) error {
	if parsed, err := url.Parse(address); err != nil || parsed.Scheme != "https" || parsed.Host == "" || "https://"+parsed.Host != address {
		return fmt.Errorf("the address of an access broker must be https and a host alone, such as https://access.example.com, not %q", address)
	}
	return nil
}

// CallbackPath is where the command line waits for a browser to come back, on a
// loopback port that it picks as it starts.
const CallbackPath = "/callback"

// CommandLine is the client that people sign in with from the command line, which
// the sign-in server beside the API at address has to know by its ID.
func CommandLine(address string) oauth.Client {
	return oauth.Client{ID: address + Path + "/cli", Name: "Telltale command line", RedirectURIs: []string{"http://127.0.0.1" + CallbackPath},
		GrantTypes: []string{"authorization_code", "refresh_token"}}
}

// New serves the API at Path and under it.
func New(options Options) (http.Handler, error) {
	if options.Broker == nil || options.Verify == nil || options.Deliver == nil || options.Log == nil || options.Challenge == "" {
		return nil, errors.New("the access API needs a broker, a verifier, a way to deliver, a challenge and a log")
	}
	if err := CheckAddress(options.Address); err != nil {
		return nil, err
	}
	s := &server{options}
	mux := http.NewServeMux()
	mux.Handle("GET "+Path+"/roles", s.as(func(r *http.Request, by who) (any, error) {
		return list(s.Broker.Offers(r.Context(), by.caller))
	}))
	mux.Handle("GET "+Path+"/grants", s.as(s.grants))
	mux.Handle("POST "+Path+"/grants", s.as(s.request))
	mux.Handle("GET "+Path+"/grants/{id}", s.as(func(r *http.Request, by who) (any, error) {
		g, err := s.Broker.Find(r.Context(), by.caller, r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return s.show(r.Context(), by, g)
	}))
	mux.Handle("POST "+Path+"/grants/{id}/credential", s.as(s.credential))
	mux.Handle("POST "+Path+"/grants/{id}/revoke", s.as(func(r *http.Request, by who) (any, error) {
		return struct{}{}, s.Broker.Revoke(r.Context(), by.caller, r.PathValue("id"))
	}))
	mux.HandleFunc("POST "+oauth.TokenPath, s.exchange)
	mux.Handle("GET "+Path+administration+"/grants", s.as(s.everybodys))
	mux.Handle("POST "+Path+administration+"/revoke", s.as(s.revokeAll))
	return mux, nil
}

// list is never null in JSON.
func list[T any](values []T, err error) ([]T, error) {
	if values == nil {
		values = []T{}
	}
	return values, err
}

// who makes a request, and with which device if they are a person.
type who struct {
	caller *identity.Caller
	device string
}

// problem is an error with a status, whose text is for the caller.
type problem struct {
	status int
	text   string
	cause  error
}

func (p *problem) Error() string { return p.text }

func malformed(text string) error { return &problem{status: http.StatusBadRequest, text: text} }

func unavailable(cause error) error {
	return &problem{status: http.StatusServiceUnavailable, text: "the broker cannot check who you are now: try again", cause: cause}
}

func (s *server) as(handle func(*http.Request, who) (any, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entry := Entry{Event: "access", Method: r.Method, Path: r.URL.Path, Status: http.StatusOK}
		by, err := s.identify(r)
		if by.caller != nil {
			entry.Issuer, entry.Sub = by.caller.Provider, by.caller.Subject
		}
		var answer any
		if err == nil {
			answer, err = handle(r, by)
		}
		if err != nil {
			var known *problem
			switch {
			case errors.As(err, &known):
			case errors.Is(err, broker.ErrRefused):
				known = &problem{status: http.StatusForbidden, text: err.Error()}
			default:
				known = &problem{status: http.StatusInternalServerError, text: "the broker failed; see its log", cause: err}
			}
			entry.Status, entry.Reason, answer = known.status, known.text, Problem{known.text}
			if known.cause != nil {
				entry.Reason += ": " + known.cause.Error()
			}
		}
		if entry.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", s.Challenge)
		}
		s.Log(entry)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(entry.Status)
		_ = json.MarshalWrite(w, answer)
	})
}

func (s *server) identify(r *http.Request) (who, error) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	bound := strings.EqualFold(scheme, proof.Header)
	if len(r.Header.Values("Authorization")) != 1 || !bound && !strings.EqualFold(scheme, "Bearer") || token == "" {
		return who{}, &problem{status: http.StatusUnauthorized, text: "sign in first"}
	}
	caller, own, err := s.Verify(r.Context(), token)
	if errors.Is(err, ErrUnavailable) {
		return who{}, unavailable(err)
	}
	if err != nil || caller == nil {
		return who{}, &problem{status: http.StatusUnauthorized, text: "the token is not accepted: sign in again", cause: err}
	}
	if !principal.Person(caller) {
		return who{caller: caller}, nil
	}
	if !bound {
		return who{caller: caller}, &problem{status: http.StatusUnauthorized, text: "a person's token must come with a proof of its device"}
	}
	device, err := s.Broker.Prove(r, s.Address, token)
	switch {
	case errors.Is(err, broker.ErrRefused):
		return who{caller: caller}, &problem{status: http.StatusUnauthorized, text: err.Error()}
	case err != nil:
		return who{caller: caller}, unavailable(err)
	case own == "" || own != device:
		return who{caller: caller}, &problem{status: http.StatusUnauthorized, text: "the token belongs to another device: sign in on this one"}
	}
	return who{caller: caller, device: device}, nil
}

// body reads what a request says, which should be what.
func body(r *http.Request, into any, what string) error {
	if kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || kind != "application/json" {
		return malformed("the request must be JSON")
	}
	text, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil || len(text) > maxBody {
		return malformed("the request is too long or was cut off")
	}
	if err := json.Unmarshal(text, into, json.RejectUnknownMembers(true)); err != nil {
		return malformed("the request is not " + what + ": " + err.Error())
	}
	return nil
}

func (s *server) grants(r *http.Request, by who) (any, error) {
	held, err := s.Broker.Held(r.Context(), by.caller)
	if err != nil {
		return nil, err
	}
	shown := make([]Grant, len(held))
	for i := range held {
		if shown[i], err = s.show(r.Context(), by, &held[i]); err != nil {
			return nil, err
		}
	}
	return shown, nil
}

func (s *server) request(r *http.Request, by who) (any, error) {
	var wish Wish
	if err := body(r, &wish, "a wish for a role"); err != nil {
		return nil, err
	}
	// More would overflow a duration, and could come out as an allowed one.
	if wish.Minutes < 1 || wish.Minutes > maxMinutes {
		return nil, malformed("say for how many minutes")
	}
	g, err := s.Broker.Request(r.Context(), by.caller, broker.Wish{Policy: wish.Policy, Role: wish.Role, Reason: wish.Reason, Access: wish.Access,
		Duration: time.Duration(wish.Minutes) * time.Minute, Device: by.device})
	if err != nil {
		return nil, err
	}
	return s.show(r.Context(), by, g)
}
