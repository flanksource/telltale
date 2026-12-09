package endpoint

import (
	"errors"
	"fmt"
	"strings"
)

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
	// Scope limits the credential the endpoint sends upstream, so the
	// upstream enforces it too. Only connections that mint short-lived
	// credentials take one.
	Scope *Scope `json:"scope,omitempty"`
}

// Scope is what a minted credential may reach. A GitHub App connection mints
// installation tokens for these repositories, named without their owner,
// with these permissions, such as {issues: read}; either left empty keeps
// the installation's full grant.
type Scope struct {
	Repositories []string          `json:"repositories,omitempty"`
	Permissions  map[string]string `json:"permissions,omitempty"`
}

func (p Policy) Validate() error {
	if p.Name == "" {
		return fmt.Errorf("endpoint name is required")
	}
	if err := p.Inject.validate(); err != nil {
		return fmt.Errorf("endpoint %s: %w", p.Name, err)
	}
	if err := p.Scope.validate(); err != nil {
		return fmt.Errorf("endpoint %s: %w", p.Name, err)
	}
	return nil
}

// validate refuses what no upstream could mint a credential for: a
// repository named with its owner, as EgressPolicy actions name it, or an
// empty repository, permission or access level.
func (s *Scope) validate() error {
	if s == nil {
		return nil
	}
	var errs []error
	for _, repository := range s.Repositories {
		if repository == "" || strings.ContainsAny(repository, `/\`) {
			errs = append(errs, fmt.Errorf("scope.repositories: %q must be a repository name without its owner", repository))
		}
	}
	for permission, access := range s.Permissions {
		if permission == "" || access == "" {
			errs = append(errs, fmt.Errorf("scope.permissions: %q needs a name and an access level, such as contents: read", permission))
		}
	}
	return errors.Join(errs...)
}
