// Package broker keeps grants of access: who asked for a role of an
// AccessPolicy, who agreed, and until when it lasts. Each step is decided on the
// policy of that moment, and none happens without a record of it.
//
// It issues no credential itself. Whoever does that asks Redeem and Renew first,
// and gives out nothing that outlives the Lease.
package broker

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/principal"
)

const (
	// RequestLifetime is how long a request waits for those who have to agree.
	RequestLifetime = 30 * time.Minute
	// CredentialLifetime is how long a credential can outlast a revocation.
	CredentialLifetime = 15 * time.Minute
)

// ErrRefused is every refusal, as opposed to a failure. Its text is for the
// caller.
var ErrRefused = errors.New("refused")

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRefused}, args...)...)
}

// errUnknown is also what somebody learns of a grant that is not theirs.
var errUnknown = refuse("there is no such grant")

// Options are what a broker is made of.
type Options struct {
	// Database holds the tables of Schema: SQLite, or D1. RevokeAll also needs those
	// of the sign-in there (pkg/proxy/signin).
	Database *sql.DB
	// Policies are those of the moment, which must have been validated.
	Policies func(ctx context.Context) ([]access.AccessPolicy, error)
	// Deployment are Cedar rules above those of every policy, if any.
	Deployment *cedar.Policies
	// Administers reports whether a caller can change the policies. They can
	// also see and take back anybody's grant.
	Administers func(ctx context.Context, caller *identity.Caller) (bool, error)
	// Verify checks a second factor. Without it, no step that needs one happens.
	Verify func(ctx context.Context, step Step) error
	// Alert tells the approvers of an emergency. Without it, there are none.
	Alert func(ctx context.Context, grant Grant) error
	// Transform evaluates CEL. Without it, a policy with transform.grant grants
	// nothing.
	Transform func(ctx context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error)
	// Opens are the ways of a role that give something to use. Without it, none do.
	Opens func(role *access.Role) []credential.Access
	// Now is time.Now, but for tests.
	Now func() time.Time
}

// Step is what somebody proves with a second factor that they want. Their
// Answer must be to a challenge for this action on this grant.
type Step struct {
	Action string
	Grant  Grant
	Caller *identity.Caller
	Answer []byte
}

// Broker keeps grants.
type Broker struct{ Options }

// New is a broker on a database that has the tables of Schema.
func New(options Options) (*Broker, error) {
	if options.Database == nil || options.Policies == nil || options.Administers == nil {
		return nil, errors.New("an access broker needs a database, policies and a way to know their administrators")
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	return &Broker{Options: options}, nil
}

// State is where a grant is in its life.
type State string

const (
	// Requested waits for a second factor, an approver or both.
	Requested State = "requested"
	// Approved can be redeemed, and its time runs.
	Approved State = "approved"
	// Active has been redeemed, and can be renewed.
	Active  State = "active"
	Denied  State = "denied"
	Revoked State = "revoked"
	Expired State = "expired"
)

// Usable reports whether a grant in this state can give credentials.
func (s State) Usable() bool { return s == Approved || s == Active }

const openStates = `'requested', 'approved', 'active'`

// Grant is a role that somebody asked for.
type Grant struct {
	ID       string            `json:"id"`
	Policy   string            `json:"policy"`
	Role     string            `json:"role"`
	State    State             `json:"state"`
	Access   credential.Access `json:"access,omitempty"`
	Reason   string            `json:"reason,omitempty"`
	Duration time.Duration     `json:"duration"`
	Device   string            `json:"device,omitempty"`
	Created  time.Time         `json:"created"`
	// Ends is when the request is over while it is Requested, and after that
	// when the grant is.
	Ends time.Time `json:"ends"`
	// Requester has the claims of when they asked.
	Requester *identity.Caller `json:"-"`
	// Confirms and Approves are what it needs: the requester's second factor and
	// somebody else's approval.
	Confirms  bool   `json:"confirms"`
	Confirmed bool   `json:"confirmed"`
	Approves  bool   `json:"approves"`
	Approved  bool   `json:"approved"`
	Approver  Holder `json:"approver,omitzero"`

	digest string
}

// Holder is one person or workload.
type Holder struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
}

func (h Holder) is(caller *identity.Caller) bool {
	return caller != nil && h.Subject != "" && h.Issuer == caller.Provider && h.Subject == caller.Subject
}

func (g *Grant) holder() Holder {
	return Holder{Issuer: g.Requester.Provider, Subject: g.Requester.Subject}
}

func (g *Grant) open() bool { return g.State == Requested || g.State == Approved || g.State == Active }

// in refuses a grant that is not in a state, saying where it is instead.
func (g *Grant) in(state State) error {
	switch {
	case g.State == state:
		return nil
	case g.State == Expired:
		return refuse("it is over")
	case g.State == Requested:
		return refuse("it is not approved yet")
	case g.State == Approved && state == Active:
		return refuse("it is not in use yet")
	case g.State == Active:
		return refuse("it is in use already")
	}
	return refuse("it is %s", g.State)
}

// Wish is what somebody asks for. Without Access it is the role's default.
type Wish struct {
	Policy   string
	Role     string
	Reason   string
	Duration time.Duration
	Access   credential.Access
	// Fixed refuses a grant whose access transform.grant changes, for who can use no
	// other.
	Fixed bool
	// Device is what a person's credentials are bound to, such as the thumbprint
	// of its key. The caller of this package must have checked that they hold it.
	Device string
}

// Request asks for a role. The grant can be redeemed at once if nobody has to
// agree, and otherwise waits for Confirm, Approve or both.
func (b *Broker) Request(ctx context.Context, caller *identity.Caller, wish Wish) (*Grant, error) {
	if caller == nil {
		return nil, refuse("a grant needs a caller")
	}
	if err := b.Expire(ctx); err != nil {
		return nil, err
	}
	policy, role, err := b.role(ctx, wish.Policy, wish.Role)
	if err != nil {
		return nil, err
	}
	if principal.Person(caller) && wish.Device == "" {
		return nil, refuse("a person's grant needs a device")
	}
	if role.Emergency && b.Alert == nil {
		return nil, refuse("role %s is for emergencies, and nothing here tells its approvers", role.Name)
	}
	if wish.Access == "" && len(role.Access) > 0 {
		wish.Access = role.Access[0]
	}
	wish.Reason = strings.TrimSpace(wish.Reason)
	digest, err := role.Digest()
	if err != nil {
		return nil, err
	}
	now := b.Now().Truncate(time.Second)
	g := &Grant{ID: rand.Text(), Policy: policy.Name, Role: role.Name, State: Requested, Reason: wish.Reason, Device: wish.Device, Created: now, Requester: caller, digest: digest,
		Confirms: role.Approval == access.SelfTwoFactor || role.Approval == access.TwoMan, Approves: role.Approval == access.TwoMan}
	// Whom the role is not for learns that, and nothing of its transforms.
	g.Access, g.Duration = wish.Access, wish.Duration.Truncate(time.Second)
	if _, err := b.decide(ctx, policy, g, access.ActionRequest, caller); err != nil {
		return nil, err
	}
	if err := b.transform(ctx, policy, role, g); err != nil {
		return nil, err
	}
	if wish.Fixed && g.Access != wish.Access {
		return nil, refuse("transform.grant changes the access of role %s to %q, and they can only use %q", role.Name, g.Access, wish.Access)
	}
	if g.Duration < time.Minute {
		return nil, refuse("a grant lasts at least a minute")
	}
	rules, err := b.decide(ctx, policy, g, access.ActionRequest, caller)
	if err != nil {
		return nil, err
	}
	g.Ends = now.Add(RequestLifetime)
	if !g.Confirms && !g.Approves {
		g.State, g.Ends = Approved, now.Add(g.Duration)
	}
	if err := b.insert(ctx, g, rules); err != nil {
		return nil, err
	}
	return g, nil
}

// role finds a role in the policies of the moment. None is found by a name that
// another policy has too: access.CheckNames says why.
func (b *Broker) role(ctx context.Context, policy, name string) (*access.AccessPolicy, *access.Role, error) {
	policies, err := b.Policies(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("read the access policies: %w", err)
	}
	var found *access.AccessPolicy
	for i := range policies {
		if policies[i].Name != policy {
			continue
		}
		if found != nil {
			return nil, nil, fmt.Errorf("there are two access policies named %q", policy)
		}
		found = &policies[i]
	}
	if found == nil {
		return nil, nil, refuse("there is no policy %q", policy)
	}
	at := slices.IndexFunc(found.Spec.Roles, func(role access.Role) bool { return role.Name == name })
	if at < 0 {
		return nil, nil, refuse("role %q is not offered to them", name)
	}
	for i := range policies {
		if &policies[i] != found && slices.ContainsFunc(policies[i].Spec.Roles, func(role access.Role) bool { return role.Name == name }) {
			return nil, nil, refuse("more than one policy has a role %q: one of them must be renamed", name)
		}
	}
	return found, &found.Spec.Roles[at], nil
}

// decide has the policy decide on a step, and gives the ids of the rules that
// allow it.
func (b *Broker) decide(ctx context.Context, policy *access.AccessPolicy, g *Grant, action string, caller *identity.Caller) ([]string, error) {
	administers, err := b.Administers(ctx, g.Requester)
	if err != nil {
		return nil, fmt.Errorf("find who administers the policies: %w", err)
	}
	ask := access.Ask{Action: action, Role: g.Role, Caller: caller, Reason: g.Reason, Duration: g.Duration, Access: g.Access, Administers: administers}
	if action == access.ActionApprove {
		ask.Requester = g.Requester
	}
	decision, err := policy.Decide(b.Deployment, ask)
	switch {
	case err != nil:
		return nil, refuse("%w", err)
	case !decision.Allow && len(decision.Rules) == 0:
		return nil, refuse("no rule permits it")
	case !decision.Allow:
		return nil, refuse("by the policy's %s", strings.Join(decision.Rules, ", "))
	}
	return decision.Rules, nil
}

// current is the policy of a grant, if the role is still what was asked for.
func (b *Broker) current(ctx context.Context, g *Grant) (*access.AccessPolicy, *access.Role, error) {
	policy, role, err := b.role(ctx, g.Policy, g.Role)
	if err != nil {
		return nil, nil, err
	}
	now, err := role.Digest()
	if err != nil {
		return nil, nil, err
	}
	if now != g.digest {
		return nil, nil, refuse("role %s has changed since: ask for it again", g.Role)
	}
	return policy, role, nil
}
