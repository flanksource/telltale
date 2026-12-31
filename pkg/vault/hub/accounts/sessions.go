package accounts

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub"
)

// sessions checks the tokens that Clerk gives the page for somebody who signed in.
type sessions struct {
	issuer string
	// page is the origin that a token has to be made for. An app at Clerk can have others.
	page string
	keys *identity.Keys
}

type session struct {
	jwt.RegisteredClaims
	Page string `json:"azp"`
	// ID is what a token has that is of a session, and not of an app that somebody let in.
	ID string `json:"sid"`
	// State is pending while somebody still has to do something to sign in.
	State string `json:"sts"`
}

var (
	errSession = &hub.Refusal{Status: http.StatusUnauthorized, Reason: errors.New("nobody is signed in: sign in again")}
	// errPending is no reason to sign in again: Clerk would say the same.
	errPending = &hub.Refusal{Status: http.StatusForbidden, Reason: errors.New("your sign-in isn't finished: Clerk still asks for something, such as an organization, and whoever runs this hub can turn that off there")}
	errClerk   = &hub.Refusal{Status: http.StatusServiceUnavailable, Reason: errors.New("who is signed in can't be checked now: try again")}
)

// account is who sent a request, as Clerk names them.
func (s *sessions) account(r *http.Request) (string, error) {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return "", errSession
	}
	scheme, token, _ := strings.Cut(headers[0], " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return "", errSession
	}
	var is session
	_, err := jwt.ParseWithClaims(token, &is, s.keys.Find, jwt.WithIssuer(s.issuer), jwt.WithExpirationRequired(),
		jwt.WithLeeway(10*time.Second), jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}))
	if errors.Is(err, identity.ErrKeys) {
		return "", errClerk
	}
	if err != nil || is.Subject == "" || is.ID == "" || is.Page != s.page {
		return "", errSession
	}
	if is.State == "pending" {
		return "", errPending
	}
	return is.Subject, nil
}
