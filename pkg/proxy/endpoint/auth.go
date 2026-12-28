package endpoint

import (
	"errors"
	"fmt"
	"strings"
)

// Policy is a named route to one connection, which authenticates what it
// forwards: Match narrows the targets it routes, and Inject when the
// connection's credential is used. An EgressPolicy says who may do what
// through it.
type Policy struct {
	Name       string `json:"name" clicky:"required,desc=Name that EgressPolicies refer to it by"`
	Connection string `json:"connection,omitempty" clicky:"desc=The connection whose address and credential it uses"`
	// Placeholder is the stand-in a client sends in place of the credential.
	// The default inject mode authenticates only requests that carry it, so
	// it is required there; it is written out, not generated, so it can take
	// whatever shape the client checks a credential for. Anywhere else, it is
	// refused as exfiltration.
	Placeholder string `json:"placeholder,omitempty" clicky:"desc=What a client sends in place of the credential; required unless inject.mode is add or replace"`
	// Match are the targets this endpoint routes within the connection's
	// address, in the connection type's target grammar; empty routes all.
	Match  []string `json:"match,omitempty" clicky:"desc=The targets to route within the address of the connection; empty routes all"`
	Inject Inject   `json:"inject,omitzero" clicky:"required,desc=When a request gets the credential"`
	// Scope limits the credential the endpoint sends upstream, so the
	// upstream enforces it too. Only connections that mint short-lived
	// credentials take one.
	Scope *Scope `json:"scope,omitempty" clicky:"desc=Limits of a credential that the connection mints such as a token of a GitHub App"`
}

// Scope is what a minted credential may reach. A GitHub App connection mints
// installation tokens for these repositories, named without their owner,
// with these permissions, such as {issues: read}; either left empty keeps
// the installation's full grant.
type Scope struct {
	Repositories []string          `json:"repositories,omitempty" clicky:"desc=Repository names without the owner; empty keeps all of the installation's"`
	Permissions  map[string]string `json:"permissions,omitempty" clicky:"desc=What the credential can do such as issues: read; empty keeps all of the installation's"`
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
// repository named with its owner, as an EgressPolicy names it, or an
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
