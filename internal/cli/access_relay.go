package cli

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/flanksource/telltale/pkg/access/credential"
)

// renewBefore is how long before its end a session is renewed. A request that
// takes longer has been let through already.
const renewBefore = 2 * time.Minute

// relay stands between a command and the access gateway for as long as the command
// runs. The command gets a key that works here alone, and never what the gateway
// takes, which is renewed as it ends.
type relay struct {
	key    string
	server *http.Server
	at     string
	// transport reaches the gateway.
	transport http.RoundTripper
	// renew is a new credential of a role.
	renew func(ctx context.Context, role string) (credential.Issued, error)

	mu       sync.Mutex
	sessions map[string]*renewed
}

// renewed is a session that is renewed by one request at a time.
type renewed struct {
	mu sync.Mutex
	credential.Session
	expires time.Time
}

func newRelay(renew func(context.Context, string) (credential.Issued, error), transport http.RoundTripper) (*relay, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen for the command: %w", err)
	}
	r := &relay{key: "telltale-" + rand.Text(), at: "http://" + listener.Addr().String(), renew: renew, transport: transport, sessions: map[string]*renewed{}}
	r.server = &http.Server{Handler: r, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = r.server.Serve(listener) }()
	return r, nil
}

// close ends every request that is still under way: the command is over.
func (r *relay) close() error { return r.server.Close() }

// add relays a session of a role until it expires, and gives the one for the
// command.
func (r *relay) add(role string, session credential.Session, expires time.Time) credential.Session {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sessions[role] = &renewed{Session: session, expires: expires}
	return credential.Session{Address: r.at + "/" + role, Token: r.key, Account: session.Account}
}

func (r *relay) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	scheme, given, _ := strings.Cut(request.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || given == "" {
		given = request.Header.Get("X-Api-Key")
	}
	if subtle.ConstantTimeCompare([]byte(given), []byte(r.key)) != 1 {
		refuseRelayed(w, http.StatusUnauthorized, "send the key that telltale access exec gave to the command")
		return
	}
	role, _, _ := strings.Cut(strings.TrimPrefix(request.URL.EscapedPath(), "/"), "/")
	r.mu.Lock()
	session := r.sessions[role]
	r.mu.Unlock()
	if session == nil {
		refuseRelayed(w, http.StatusNotFound, "the command does not have a role at this address")
		return
	}
	current, err := r.current(request.Context(), role, session)
	if err != nil {
		refuseRelayed(w, http.StatusForbidden, err.Error())
		return
	}
	to, err := url.Parse(current.Address)
	if err != nil {
		refuseRelayed(w, http.StatusBadGateway, "the address of the gateway cannot be read")
		return
	}
	(&httputil.ReverseProxy{
		Transport: r.transport, FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host, p.Out.Host = to.Scheme, to.Host, to.Host
			p.Out.Header.Del("X-Api-Key")
			p.Out.Header.Set("Authorization", "Bearer "+current.Token)
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if !errors.Is(err, context.Canceled) {
				refuseRelayed(w, http.StatusBadGateway, "the access gateway cannot be reached: "+err.Error())
			}
		},
	}).ServeHTTP(w, request)
}

// current is a session that has time left, renewed if it has to be. One that could
// not be renewed is used until its end.
func (r *relay) current(ctx context.Context, role string, session *renewed) (credential.Session, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if time.Until(session.expires) > renewBefore {
		return session.Session, nil
	}
	issued, err := r.renew(ctx, role)
	if err == nil {
		var next credential.Session
		if next, err = credential.Read[credential.Session](issued); err == nil && next.Address != session.Address {
			err = errors.New("the broker names another gateway now: start the command again")
		}
		if err == nil {
			// A grant can end before renewBefore is over, and has nothing longer to give.
			session.Session, session.expires = next, issued.Expires
			return next, nil
		}
	}
	if time.Now().Before(session.expires) {
		return session.Session, nil
	}
	return credential.Session{}, fmt.Errorf("the role %s is over, or could not be renewed: %w", role, err)
}

func refuseRelayed(w http.ResponseWriter, status int, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.MarshalWrite(w, map[string]any{"type": "error", "error": map[string]any{"type": "telltale_error", "message": "telltale access exec: " + reason}})
}
