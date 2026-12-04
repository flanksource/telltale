package endpoint

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/credentials/apitoken"
)

type Auth struct {
	Mode string `json:"mode,omitempty"`
}

func (a Auth) Validate() error {
	if a.Mode != "" && a.Mode != "passthrough" && a.Mode != "token" {
		return fmt.Errorf("auth.mode must be passthrough or token")
	}
	return nil
}

// Policy is a named route to one connection, which authenticates what it
// forwards: Match narrows the targets it routes, Inject when the connection's
// credential is used, and Rules what it may do.
type Policy struct {
	Name       string `json:"name"`
	Connection string `json:"connection,omitempty"`
	Auth       Auth   `json:"auth,omitzero"`
	// Placeholder is the stand-in a client sends in place of the credential.
	// The default inject mode authenticates only requests that carry it, so
	// it is required there; it is written out, not generated, so it can take
	// whatever shape the client checks a credential for. Anywhere else, it is
	// refused as exfiltration.
	Placeholder string `json:"placeholder,omitempty"`
	// Match are the targets this endpoint routes within the connection's
	// address, in the connection type's target grammar; empty routes all.
	Match  []string `json:"match,omitempty"`
	Inject Inject   `json:"inject,omitzero"`
	// Rules authorize what a routed request does; empty permits everything
	// Match routes.
	Rules []Rule `json:"rules,omitempty"`
}

func (p Policy) Validate() error {
	if err := p.Auth.Validate(); err != nil {
		return err
	}
	if p.Name == "" {
		return fmt.Errorf("endpoint name is required")
	}
	if err := errors.Join(p.Inject.validate(), validateRules(p.Rules)); err != nil {
		return fmt.Errorf("endpoint %s: %w", p.Name, err)
	}
	if p.Auth.Mode == "token" && (!strings.HasPrefix(p.Connection, "connection://") || strings.TrimPrefix(p.Connection, "connection://") == "") {
		return fmt.Errorf("token endpoint requires a connection:// backend")
	}
	return nil
}

func (p Policy) Authorize(ctx context.Context, raw string, verifier *apitoken.Verifier) (string, error) {
	if err := p.Validate(); err != nil {
		return "", err
	}
	if p.Auth.Mode != "token" {
		return "", nil
	}
	if verifier == nil {
		return "", fmt.Errorf("token endpoint has no verifier")
	}
	record, err := verifier.VerifyScope(ctx, raw, apitoken.ScopeProxy)
	if err != nil {
		return "", err
	}
	if !slices.Contains(record.Endpoints, p.Name) {
		return "", apitoken.ErrScope
	}
	return record.ID, nil
}

func HTTPToken(header string) (string, error) {
	if value, ok := apitoken.BearerFromHeader(header); ok {
		return value, nil
	}
	scheme, value, ok := strings.Cut(strings.TrimSpace(header), " ")
	if !ok || !strings.EqualFold(scheme, "Basic") {
		return "", apitoken.ErrMalformed
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return "", apitoken.ErrMalformed
	}
	user, password, ok := strings.Cut(string(decoded), ":")
	if !ok || user != "telltale" || password == "" {
		return "", apitoken.ErrMalformed
	}
	return password, nil
}
