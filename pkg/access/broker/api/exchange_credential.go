package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/proof"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

// Exchange gives a workload the credential of a role for the token that its platform
// signed (RFC 8693), where the audience is role: and the name of the role. It is a grant
// as any other: see broker.Exchange. The form has been read, with each parameter once.
type Exchange struct {
	Broker *broker.Broker
	// Workload is who a token of a platform speaks for, and never a person. Its error
	// must be ErrUnavailable where it could not find out.
	Workload func(ctx context.Context, token string) (*identity.Caller, error)
	// Deliver is that of Options.
	Deliver func(ctx context.Context, caller *identity.Caller, lease *broker.Lease) (*credential.Issued, error)
	Log     func(Entry)
}

// rejection is an OAuth error. Its text is for the caller, and its cause for the log.
type rejection struct {
	status int
	code   string
	text   string
	cause  error
}

func (r *rejection) Error() string { return r.text }

func reject(code, text string) error {
	return &rejection{status: http.StatusBadRequest, code: code, text: text}
}

func (e *Exchange) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	entry := Entry{Event: "exchange", Method: r.Method, Path: r.URL.Path, Status: http.StatusOK}
	tokens, err := e.exchange(r, &entry)
	if err == nil {
		e.Log(entry)
		oauth.WriteTokens(w, *tokens)
		return
	}
	refuseExchange(w, entry, err, e.Log)
}

// refuseExchange answers with why there is no token, in OAuth's words, and logs it.
func refuseExchange(w http.ResponseWriter, entry Entry, err error, log func(Entry)) {
	told, known := errors.AsType[*rejection](err)
	switch {
	case known:
	case errors.Is(err, broker.ErrRefused):
		told = &rejection{status: http.StatusBadRequest, code: "invalid_target", text: err.Error()}
	default:
		told = &rejection{status: http.StatusInternalServerError, code: "server_error", text: "the broker failed; see its log", cause: err}
	}
	entry.Status, entry.Reason = told.status, told.text
	if told.cause != nil {
		entry.Reason += ": " + told.cause.Error()
	}
	log(entry)
	oauth.WriteError(w, told.status, told.code, describable(told.text))
}

// describable has only what an error_description may have (RFC 6749, section 5.2).
func describable(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '"' || r == '\\':
			return '\''
		case r < ' ' || r > '~':
			return ' '
		}
		return r
	}, text)
}

func (e *Exchange) exchange(r *http.Request, entry *Entry) (*oauth.Tokens, error) {
	role, err := asked(r)
	if err != nil {
		return nil, err
	}
	entry.Role = role
	caller, err := e.Workload(r.Context(), r.PostForm.Get("subject_token"))
	switch {
	case errors.Is(err, ErrUnavailable):
		return nil, &rejection{status: http.StatusServiceUnavailable, code: "temporarily_unavailable", text: "the broker cannot check the token now: try again", cause: err}
	case err != nil || caller == nil:
		return nil, &rejection{status: http.StatusBadRequest, code: "invalid_request", text: "the subject_token is not one of a workload that this broker trusts, for this broker", cause: err}
	case principal.Person(caller):
		return nil, reject("invalid_request", "the subject_token is a person's, and only a workload's can be exchanged")
	}
	entry.Issuer, entry.Sub = caller.Provider, caller.Subject
	lease, err := e.Broker.Exchange(r.Context(), caller, role)
	if err != nil {
		return nil, err
	}
	entry.Grant = lease.Grant.ID
	made, err := e.Deliver(r.Context(), caller, lease)
	if err != nil {
		return nil, &rejection{status: http.StatusBadGateway, code: "server_error", text: "there is no credential for the role now; the log of the broker says why", cause: err}
	}
	token, err := access.Token(*made)
	if err != nil {
		return nil, err
	}
	// Rounded down, so that nobody uses it for longer than it lasts.
	lasts := made.Expires.Sub(e.Broker.Now()) / time.Second
	if lasts < 1 {
		return nil, fmt.Errorf("the credential of %s is over already", role)
	}
	return &oauth.Tokens{Access: token, Issued: oauth.TokenTypeAccessToken, Type: oauth.Bearer, Seconds: int64(lasts)}, nil
}

// asked is the role that a request is for. What would give the token another meaning is
// refused, since leaving it out would go unnoticed: somebody else who acts, other
// limits, or a client that has to prove itself. Anything else that is not known has to
// be ignored (RFC 6749, section 3.2).
func asked(r *http.Request) (string, error) {
	form := r.PostForm
	for _, name := range []string{"actor_token", "actor_token_type", "scope", "resource"} {
		if form.Get(name) != "" {
			return "", reject("invalid_request", name+" is not supported: the role alone says what the token is for, and who has it is the subject_token's")
		}
	}
	if r.Header.Get("Authorization") != "" || r.Header.Get(proof.Header) != "" || form.Get("client_secret") != "" || form.Get("client_assertion") != "" {
		return "", reject("invalid_client", "an exchange has no client that proves itself: send the subject_token alone")
	}
	if kind := form.Get("requested_token_type"); kind != "" && kind != oauth.TokenTypeAccessToken {
		return "", reject("invalid_request", "requested_token_type must be left out, or be "+oauth.TokenTypeAccessToken)
	}
	if form.Get("subject_token") == "" || form.Get("subject_token_type") != oauth.TokenTypeJWT {
		return "", reject("invalid_request", "send the workload's token as subject_token, with the subject_token_type "+oauth.TokenTypeJWT)
	}
	role, named := strings.CutPrefix(form.Get("audience"), oauth.RoleAudience)
	if !named || role == "" {
		return "", reject("invalid_target", "audience must be role: and the name of a role, such as role:orders-api")
	}
	return role, nil
}
