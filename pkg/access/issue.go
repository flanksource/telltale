package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Issuers are what a broker can open roles with.
type Issuers struct {
	// Install make credentials to give away, by type of target.
	Install map[string]credential.Issuer
	// Gateway holds the others, if there is one.
	Gateway *Gateway
}

// Opens are the ways of a role that give something to use, in its own order.
func (i Issuers) Opens(role *Role) []credential.Access {
	opens := []credential.Access{}
	name, target, err := role.Chosen()
	if err != nil {
		return opens
	}
	_, gated := target.(credential.Gated)
	for _, way := range role.Access {
		if way == credential.Install && i.Install[name] != nil || way == credential.RemoteProxy && gated && i.Gateway != nil {
			opens = append(opens, way)
		}
	}
	return opens
}

// Check refuses policies with a role that this broker is to open and cannot.
func (i Issuers) Check(policies []AccessPolicy) error {
	var errs []error
	for _, policy := range policies {
		for _, role := range policy.Spec.Roles {
			name, target, err := role.Chosen()
			if err == nil && slices.Contains(i.Opens(&role), credential.Install) {
				err = i.Install[name].Check(target)
			}
			if err == nil && i.Gateway != nil && role.OIDC != nil && role.OIDC.Audience == i.Gateway.Address {
				err = errors.New("oidc: its audience is the access gateway, which the broker alone gives tokens for")
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("role %s: %w", role.Name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// Wanted is one credential to make.
type Wanted struct {
	Role *Role
	// Rules is the RulesDigest of the role's policy, which a gateway holds a pass to.
	// Nothing else needs it.
	Rules  string
	Access credential.Access
	Holder *identity.Caller
	Until  time.Time
}

// Issue makes what a role is used with. Its errors hold no secret.
func (i Issuers) Issue(ctx context.Context, want Wanted) (*credential.Issued, error) {
	name, target, err := want.Role.Chosen()
	if err != nil {
		return nil, err
	}
	if !slices.Contains(i.Opens(want.Role), want.Access) {
		return nil, fmt.Errorf("this broker cannot open role %s by access %q", want.Role.Name, want.Access)
	}
	lease := credential.Lease{Name: want.Role.Name, Role: target, Caller: want.Holder, Until: want.Until, Longest: want.Role.Longest()}
	if want.Access == credential.Install {
		return i.Install[name].Issue(ctx, lease)
	}
	session, err := i.Gateway.pass(want)
	if err != nil {
		return nil, err
	}
	return credential.New(lease, name, session)
}
