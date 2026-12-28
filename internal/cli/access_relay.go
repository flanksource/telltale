package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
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

const (
	// replaceAfter is how long a session is left alone that was renewed for the rules
	// of the gateway, so that the broker is not asked for each request while the two
	// have different ones.
	replaceAfter = 10 * time.Second
	// maxReplayed is how long a request may be that is kept, to send it again.
	maxReplayed = 8 << 20
	// maxRefusal is how much is read of an answer to see whether it is a refusal of
	// the gateway's.
	maxRefusal = 64 << 10
)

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
	// replaced is when it was last renewed because the gateway had other rules.
	replaced time.Time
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
	again, err := keep(request)
	if err != nil {
		refuseRelayed(w, http.StatusBadRequest, "the request was cut off")
		return
	}
	(&httputil.ReverseProxy{
		Transport: again.through(r, role, session, current.Token), FlushInterval: -1,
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
	err := r.next(ctx, role, session)
	if err == nil || time.Now().Before(session.expires) {
		return session.Session, nil
	}
	return credential.Session{}, fmt.Errorf("the role %s is over, or could not be renewed: %w", role, err)
}

// replace is the token to use in place of one that the gateway has other rules than.
// It is empty where there is none: the broker gave a new one a moment ago, or gives
// none now.
func (r *relay) replace(ctx context.Context, role string, session *renewed, refused string) string {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.Token == refused {
		if time.Since(session.replaced) < replaceAfter {
			return ""
		}
		session.replaced = time.Now()
		if r.next(ctx, role, session) != nil {
			return ""
		}
	}
	return session.Token
}

// next renews a session, which its caller has locked.
func (r *relay) next(ctx context.Context, role string, session *renewed) error {
	issued, err := r.renew(ctx, role)
	if err != nil {
		return err
	}
	next, err := credential.Read[credential.Session](issued)
	if err != nil {
		return err
	}
	if next.Address != session.Address {
		return errors.New("the broker names another gateway now: start the command again")
	}
	// A grant can end before renewBefore is over, and has nothing longer to give.
	session.Session, session.expires = next, issued.Expires
	return nil
}

// kept is a request that can be sent a second time.
type kept struct {
	body []byte
	// whole is whether body is all of it.
	whole bool
}

// keep reads the body of a request, unless it is long or its length is not known: it
// may be one that is written while its answer is read.
func keep(request *http.Request) (*kept, error) {
	if request.ContentLength < 0 || request.ContentLength > maxReplayed {
		return &kept{}, nil
	}
	body := make([]byte, request.ContentLength)
	if _, err := io.ReadFull(request.Body, body); err != nil {
		return nil, err
	}
	request.Body = io.NopCloser(bytes.NewReader(body))
	return &kept{body: body, whole: true}, nil
}

// through sends a request, and once more with a new token where the gateway says that
// it has other rules than the one that was used. It says so before anything goes to
// the service behind it, so nothing is done twice.
func (k *kept) through(r *relay, role string, session *renewed, used string) http.RoundTripper {
	return roundTrip(func(request *http.Request) (*http.Response, error) {
		answer, err := r.transport.RoundTrip(request)
		if err != nil || answer.StatusCode != http.StatusForbidden {
			return answer, err
		}
		text, err := io.ReadAll(io.LimitReader(answer.Body, maxRefusal))
		if err != nil {
			return nil, errors.Join(err, answer.Body.Close())
		}
		refusal := credential.ReadRefusal(text)
		if refusal != nil && refusal.Code == credential.RulesChanged {
			if token := r.replace(request.Context(), role, session, used); token != "" && k.whole {
				again := request.Clone(request.Context())
				if again.Body = http.NoBody; len(k.body) > 0 {
					again.Body = io.NopCloser(bytes.NewReader(k.body))
				}
				again.Header.Set("Authorization", "Bearer "+token)
				if err := answer.Body.Close(); err != nil {
					return nil, err
				}
				return r.transport.RoundTrip(again)
			}
		}
		answer.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(text), answer.Body), answer.Body}
		return answer, nil
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func refuseRelayed(w http.ResponseWriter, status int, reason string) {
	credential.Refusal{Message: "telltale access exec: " + reason}.Write(w, status)
}
