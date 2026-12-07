package endpoint

import (
	"errors"
	"fmt"
)

// Policy is a named route to one connection, which authenticates what it
// forwards: Principals who may use it, Match the targets it routes, Inject
// when the connection's credential is used, and Rules what it may do.
type Policy struct {
	Name       string `json:"name"`
	Connection string `json:"connection,omitempty"`
	// Principals are the verified callers that may use this endpoint, any one
	// of them; empty admits every caller the proxy admits.
	Principals []Principal `json:"principals,omitempty"`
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
	if p.Name == "" {
		return fmt.Errorf("endpoint name is required")
	}
	if err := errors.Join(p.Inject.validate(), validatePrincipals(p.Principals), validateRules(p.Rules)); err != nil {
		return fmt.Errorf("endpoint %s: %w", p.Name, err)
	}
	return nil
}
