package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

// exchange answers a token exchange (RFC 8693). The audience says what for: role: and the
// name of a role is for the credential of the role, see Exchange, and the name alone is
// for a token for the role on the access gateway. A name has no colon.
func (s *server) exchange(w http.ResponseWriter, r *http.Request) {
	entry := Entry{Event: "exchange", Method: r.Method, Path: r.URL.Path, Status: http.StatusOK}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := readOnce(r); err != nil {
		refuseExchange(w, entry, err, s.Log)
		return
	}
	if strings.HasPrefix(r.PostForm.Get("audience"), oauth.RoleAudience) {
		s.credentials().ServeHTTP(w, r)
		return
	}
	caller, session, expires, err := s.exchanged(r)
	if caller != nil {
		entry.Issuer, entry.Sub = caller.Provider, caller.Subject
	}
	if err != nil {
		refuseExchange(w, entry, err, s.Log)
		return
	}
	s.Log(entry)
	oauth.WriteTokens(w, oauth.Tokens{Access: session.Token, Issued: oauth.TokenTypeAccessToken, Type: oauth.Bearer, Seconds: int64(time.Until(expires) / time.Second)})
}

func (s *server) credentials() *Exchange {
	return &Exchange{Broker: s.Broker, Deliver: s.Deliver, Log: s.Log, Workload: func(ctx context.Context, token string) (*identity.Caller, error) {
		caller, _, err := s.Verify(ctx, token)
		return caller, err
	}}
}

// readOnce reads the form, which must not say anything twice.
func readOnce(r *http.Request) error {
	if err := r.ParseForm(); err != nil {
		return reject("invalid_request", "the form cannot be read")
	}
	for _, values := range r.PostForm {
		if len(values) > 1 {
			return reject("invalid_request", "a parameter is there more than once")
		}
	}
	return nil
}

// exchanged gives a workload a token for a role on the access gateway. Each exchange is a
// grant of its own that ends with its token, so that there is nothing to give back.
func (s *server) exchanged(r *http.Request) (caller *identity.Caller, session credential.Session, expires time.Time, err error) {
	token, name, err := exchangeForm(r.PostForm)
	if err != nil {
		return nil, session, expires, err
	}
	caller, _, err = s.Verify(r.Context(), token)
	switch {
	case errors.Is(err, ErrUnavailable):
		return nil, session, expires, &rejection{status: http.StatusServiceUnavailable, code: "temporarily_unavailable", text: "the broker cannot check the token now: try again", cause: err}
	case err != nil || caller == nil:
		return nil, session, expires, &rejection{status: http.StatusBadRequest, code: "invalid_request", text: "the subject_token is not accepted", cause: err}
	case principal.Person(caller):
		return caller, session, expires, reject("invalid_request", "a person cannot exchange a token: sign in with telltale access login")
	}
	wish, err := s.wanted(r.Context(), caller, name)
	if err != nil {
		return caller, session, expires, err
	}
	grant, err := s.Broker.Request(r.Context(), caller, wish)
	if err != nil {
		return caller, session, expires, err
	}
	lease, err := s.Broker.Redeem(r.Context(), caller, grant.ID, "")
	if err != nil {
		return caller, session, expires, err
	}
	issued, err := s.Deliver(r.Context(), caller, lease)
	if err != nil {
		return caller, session, expires, &rejection{status: http.StatusBadGateway, code: "server_error", text: "there is no credential: " + err.Error()}
	}
	session, err = credential.Read[credential.Session](*issued)
	return caller, session, issued.Expires, err
}

// exchangeForm reads what an exchange has to say, and refuses what would be left
// out of account.
func exchangeForm(form url.Values) (token, role string, err error) {
	for name, values := range form {
		if values[0] != "" && slices.Contains([]string{"actor_token", "actor_token_type", "resource", "scope"}, name) {
			return "", "", reject("invalid_request", name+" means nothing here: the audience is the name of the role")
		}
	}
	token, role = form.Get("subject_token"), form.Get("audience")
	kind, want := form.Get("subject_token_type"), form.Get("requested_token_type")
	switch {
	case form.Get("grant_type") != oauth.GrantTypeExchange:
		return "", "", reject("unsupported_grant_type", "grant_type must be "+oauth.GrantTypeExchange)
	case token == "":
		return "", "", reject("invalid_request", "subject_token is missing")
	case kind != oauth.TokenTypeJWT:
		return "", "", reject("invalid_request", "subject_token_type must be "+oauth.TokenTypeJWT)
	case want != "" && want != oauth.TokenTypeAccessToken:
		return "", "", reject("invalid_request", "requested_token_type can only be "+oauth.TokenTypeAccessToken)
	case role == "":
		return "", "", reject("invalid_request", "audience is missing: it is the name of the role")
	}
	return token, role, nil
}

// wanted is the wish for a role, by name alone, for as long as one credential lasts.
func (s *server) wanted(ctx context.Context, caller *identity.Caller, name string) (broker.Wish, error) {
	offers, err := s.Broker.Offers(ctx, caller)
	if err != nil {
		return broker.Wish{}, err
	}
	at := slices.IndexFunc(offers, func(offer access.Explanation) bool { return offer.Role == name })
	if at < 0 {
		return broker.Wish{}, reject("invalid_target", "there is no such role for this workload")
	}
	offer := offers[at]
	switch {
	case offer.Approval != access.Auto:
		return broker.Wish{}, reject("invalid_target", "the role needs somebody's approval, which an exchange cannot wait for")
	case !slices.Contains(offer.Opens, credential.RemoteProxy):
		return broker.Wish{}, reject("invalid_target", "the role does not go through the access gateway, so it has no token to exchange for")
	}
	wish := broker.Wish{Policy: offer.Policy, Role: offer.Role, Reason: "token exchange", Duration: broker.CredentialLifetime, Access: credential.RemoteProxy}
	if offer.MaxDuration != "" {
		longest, err := time.ParseDuration(offer.MaxDuration)
		if err != nil {
			return wish, err
		}
		wish.Duration = min(wish.Duration, longest)
	}
	return wish, nil
}
