package endpoint

import "fmt"

// Policy is a named route to one connection, which authenticates what it
// forwards: Match narrows the targets it routes, and Inject when the
// connection's credential is used. EgressPolicy rules say who may do what
// through it.
type Policy struct {
	Name       string `json:"name"`
	Connection string `json:"connection,omitempty"`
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
}

func (p Policy) Validate() error {
	if p.Name == "" {
		return fmt.Errorf("endpoint name is required")
	}
	if err := p.Inject.validate(); err != nil {
		return fmt.Errorf("endpoint %s: %w", p.Name, err)
	}
	return nil
}
