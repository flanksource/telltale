package broker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

// ExchangeDuration is the longest grant that Exchange asks for. A workload that keeps
// exchanging uses each for several credentials, so the record has a grant an hour and
// not one for each.
const ExchangeDuration = time.Hour

// Exchange gives a workload the use of a role that it knows only the name of. It is the
// grant that the workload has already, while that has enough time left, or else a new
// one. The credential is one token, which the workload gets to keep.
//
// It gives no role that needs anybody's agreement, and none while the last grant is
// one that somebody else revoked.
func (b *Broker) Exchange(ctx context.Context, caller *identity.Caller, name string) (*Lease, error) {
	if caller == nil || principal.Person(caller) {
		return nil, refuse("only a workload can exchange its token")
	}
	policy, role, err := b.exchangeable(ctx, caller, name)
	if err != nil {
		return nil, err
	}
	if err := b.notRevoked(ctx, caller, role); err != nil {
		return nil, err
	}
	g, err := b.standing(ctx, caller, policy.Name, role)
	if err != nil {
		return nil, err
	}
	if g == nil {
		if g, err = b.Request(ctx, caller, Wish{Policy: policy.Name, Role: role.Name, Access: credential.Install, Fixed: true, Duration: min(ExchangeDuration, role.Longest())}); err != nil {
			return nil, err
		}
	}
	return b.Use(ctx, caller, g, "")
}

// exchangeable is a role that a caller can have by its name. That there is no such role
// and that it is not for them are the same to them.
func (b *Broker) exchangeable(ctx context.Context, caller *identity.Caller, name string) (*access.AccessPolicy, *access.Role, error) {
	policies, err := b.Policies(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the access policies: %w", err)
	}
	at := slices.IndexFunc(policies, func(policy access.AccessPolicy) bool {
		return slices.ContainsFunc(policy.Offers(caller), func(role *access.Role) bool { return role.Name == name })
	})
	if at < 0 {
		return nil, nil, refuse("role %q is not offered to them", name)
	}
	policy, role, err := b.role(ctx, policies[at].Name, name)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case role.Approval != access.Auto:
		return nil, nil, refuse("role %s needs somebody to agree, whom a token exchange cannot wait for", name)
	case b.Opens == nil || !slices.Contains(b.Opens(role), credential.Install):
		return nil, nil, refuse("role %s gives no credential away: a token exchange needs one with access install", name)
	case !role.OneToken():
		return nil, nil, refuse("the credential of role %s is not one token, as those of AWS are not: ask for it at /access in place of an exchange", name)
	}
	return policy, role, nil
}

// notRevoked refuses a role whose grant somebody else took back from the workload, for
// as long as that would have lasted: the next exchange would otherwise undo it at once.
func (b *Broker) notRevoked(ctx context.Context, caller *identity.Caller, role *access.Role) error {
	revoked, err := b.read(ctx, `SELECT `+columns+` FROM access_grants WHERE issuer = ? AND subject = ? AND role = ? AND state = 'revoked' AND ends > ? AND NOT (event_issuer = issuer AND event_subject = subject) ORDER BY ends DESC LIMIT 1`,
		caller.Provider, caller.Subject, role.Name, b.Now().Unix())
	if err != nil || len(revoked) == 0 {
		return err
	}
	return refuse("their grant of role %s was revoked: there is no other by an exchange before %s", role.Name, revoked[0].Ends.UTC().Format(time.RFC3339))
}

// standing is the grant of a workload that is good for another credential, or nil.
func (b *Broker) standing(ctx context.Context, caller *identity.Caller, policy string, role *access.Role) (*Grant, error) {
	digest, err := role.Digest()
	if err != nil {
		return nil, err
	}
	held, err := b.opened(ctx, `issuer = ? AND subject = ? AND policy = ? AND role = ? AND digest = ? AND access = ? AND device = ''`,
		caller.Provider, caller.Subject, policy, role.Name, digest, string(credential.Install))
	if err != nil {
		return nil, err
	}
	for i := range held {
		// A credential that is over in a moment would be asked for again at once.
		if held[i].State.Usable() && held[i].Ends.Sub(b.Now()) >= min(CredentialLifetime, held[i].Duration/2) {
			return &held[i], nil
		}
	}
	return nil, nil
}

// Use starts to use a grant, or goes on using it.
func (b *Broker) Use(ctx context.Context, caller *identity.Caller, g *Grant, device string) (*Lease, error) {
	if g.State != Active {
		lease, err := b.Redeem(ctx, caller, g.ID, device)
		if err == nil || !errors.Is(err, ErrRefused) {
			return lease, err
		}
		// Another command of theirs may have been first.
		if now, found := b.Find(ctx, caller, g.ID); found != nil || now.State != Active {
			return nil, err
		}
	}
	return b.Renew(ctx, caller, g.ID, device)
}
