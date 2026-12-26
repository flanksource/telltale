package broker

import (
	"context"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// ActionConfirm is the requester's own second factor, for Step alone: Cedar has
// decided on the request.
const ActionConfirm = "access:confirm"

// starts sets the state and the end of a grant, for a step after which it may
// need nothing more. missing is when the other step has still to happen. The
// statement sees that for itself, since both may happen at once. Its value is
// now, and then that of seconds if it is not the column.
func starts(missing, seconds string) string {
	return `state = CASE WHEN ` + missing + ` THEN 'requested' ELSE 'approved' END, ends = CASE WHEN ` + missing + ` THEN ends ELSE ? + ` + seconds + ` END`
}

// Confirm records the second factor of who asked.
func (b *Broker) Confirm(ctx context.Context, caller *identity.Caller, id string, answer []byte) (*Grant, error) {
	g, err := b.own(ctx, caller, id)
	if err != nil {
		return nil, err
	}
	switch {
	case g.State != Requested:
		return nil, g.in(Requested)
	case !g.Confirms || g.Confirmed:
		return nil, refuse("it needs no second factor of theirs")
	}
	policy, role, err := b.current(ctx, g)
	if err != nil {
		return nil, err
	}
	rules, err := b.decide(ctx, policy, g, access.ActionRequest, caller)
	if err != nil {
		return nil, err
	}
	if err := b.verify(ctx, Step{Action: ActionConfirm, Grant: *g, Caller: caller, Answer: answer}); err != nil {
		return nil, err
	}
	if role.Emergency {
		if b.Alert == nil {
			return nil, refuse("nothing here tells the approvers of an emergency")
		}
		if err := b.Alert(ctx, *g); err != nil {
			return nil, refuse("the approvers could not be told: %w", err)
		}
	}
	now := b.Now().Unix()
	return b.step(ctx, g, Requested, change{event: "confirmed", by: caller, rules: rules,
		set:   `confirmed = ?, ` + starts(`approves = 1 AND approved = 0`, `seconds`),
		where: `id = ? AND state = 'requested' AND confirmed = 0 AND ends > ?`, values: []any{now, now, id, now}})
}

// Approve records that somebody else agrees, for as long as was asked or for
// less. Without a duration it is for as long as was asked.
func (b *Broker) Approve(ctx context.Context, approver *identity.Caller, id string, duration time.Duration, answer []byte) (*Grant, error) {
	g, err := b.find(ctx, id)
	if err != nil {
		return nil, err
	}
	if g.State != Requested {
		return nil, g.in(Requested)
	}
	if g.Approved {
		return nil, refuse("it is approved already")
	}
	switch duration = duration.Truncate(time.Second); {
	case duration == 0:
	case duration < time.Minute:
		return nil, refuse("a grant lasts at least a minute")
	case duration > g.Duration:
		return nil, refuse("that is longer than they asked for")
	default:
		g.Duration = duration
	}
	policy, _, err := b.current(ctx, g)
	if err != nil {
		return nil, err
	}
	rules, err := b.decide(ctx, policy, g, access.ActionApprove, approver)
	if err != nil {
		return nil, err
	}
	if err := b.verify(ctx, Step{Action: access.ActionApprove, Grant: *g, Caller: approver, Answer: answer}); err != nil {
		return nil, err
	}
	now, seconds := b.Now().Unix(), int64(g.Duration/time.Second)
	return b.step(ctx, g, Requested, change{event: "approved", by: approver, rules: rules,
		set:    `approved = ?, approver_issuer = ?, approver_subject = ?, seconds = ?, ` + starts(`confirms = 1 AND confirmed = 0`, `?`),
		where:  `id = ? AND state = 'requested' AND approved = 0 AND ends > ?`,
		values: []any{now, approver.Provider, approver.Subject, seconds, now, seconds, id, now}})
}

// Deny ends a request. Only those can who could approve it, though Cedar may
// keep them from that.
func (b *Broker) Deny(ctx context.Context, approver *identity.Caller, id string) error {
	g, err := b.find(ctx, id)
	if err != nil {
		return err
	}
	if g.State != Requested {
		return g.in(Requested)
	}
	policy, _, err := b.current(ctx, g)
	if err != nil {
		return err
	}
	if _, err := policy.Decide(b.Deployment, access.Ask{Action: access.ActionApprove, Role: g.Role, Caller: approver, Requester: g.Requester, Reason: g.Reason, Duration: g.Duration, Access: g.Access}); err != nil {
		return refuse("%w", err)
	}
	_, err = b.step(ctx, g, Requested, change{event: "denied", by: approver, set: `state = 'denied'`, where: `id = ? AND state = 'requested'`, values: []any{id}})
	return err
}

// Lease is a grant that a credential may now be issued for, until Until.
type Lease struct {
	Grant Grant
	// Target is what the role opened as this was decided.
	Target access.Target
	Until time.Time
}

// Redeem starts to use a grant, once and on the device that it is for.
func (b *Broker) Redeem(ctx context.Context, caller *identity.Caller, id, device string) (*Lease, error) {
	return b.lease(ctx, caller, id, device, access.ActionRedeem, Approved, "redeemed")
}

// Renew keeps using one, for the next credential.
func (b *Broker) Renew(ctx context.Context, caller *identity.Caller, id, device string) (*Lease, error) {
	return b.lease(ctx, caller, id, device, access.ActionRenew, Active, "renewed")
}

func (b *Broker) lease(ctx context.Context, caller *identity.Caller, id, device, action string, from State, event string) (*Lease, error) {
	g, err := b.own(ctx, caller, id)
	if err != nil {
		return nil, err
	}
	if g.Device != device {
		return nil, refuse("it is for another device")
	}
	if err := g.in(from); err != nil {
		return nil, err
	}
	policy, role, err := b.current(ctx, g)
	if err != nil {
		return nil, err
	}
	rules, err := b.decide(ctx, policy, g, action, caller)
	if err != nil {
		return nil, err
	}
	now := b.Now()
	g, err = b.step(ctx, g, from, change{event: event, by: caller, rules: rules, set: `state = 'active'`,
		where: `id = ? AND state = ? AND device = ? AND ends > ?`, values: []any{id, string(from), device, now.Unix()}})
	if err != nil {
		return nil, err
	}
	until := now.Add(CredentialLifetime)
	if until.After(g.Ends) {
		until = g.Ends
	}
	return &Lease{Grant: *g, Target: role.Target, Until: until}, nil
}

// Revoke ends a grant or a request. Its holder can, who approved it, and who
// administers the policies. The policy is not asked, so that it always works.
func (b *Broker) Revoke(ctx context.Context, by *identity.Caller, id string) error {
	g, err := b.find(ctx, id)
	if err != nil {
		return err
	}
	if !g.holder().is(by) && !g.Approver.is(by) {
		if administers, err := b.administers(ctx, by); err != nil || !administers {
			if err == nil {
				err = errUnknown
			}
			return err
		}
	}
	if !g.open() {
		return g.in(Active)
	}
	_, err = b.step(ctx, g, "", change{event: "revoked", by: by, set: `state = 'revoked'`, where: `id = ? AND state IN (` + openStates + `)`, values: []any{id}})
	return err
}

// RevokeAll ends all that somebody holds: their own, or anybody's for who
// administers the policies.
func (b *Broker) RevokeAll(ctx context.Context, by *identity.Caller, whose Holder) error {
	if whose.Issuer == "" || whose.Subject == "" {
		return refuse("say whose grants to end")
	}
	if !whose.is(by) {
		if administers, err := b.administers(ctx, by); err != nil {
			return err
		} else if !administers {
			return refuse("only an administrator of the policies can end the grants of others")
		}
	}
	// One statement, so that none asked for meanwhile is left out.
	where, values := `issuer = ? AND subject = ? AND state IN (`+openStates+`)`, []any{whose.Issuer, whose.Subject}
	if whose.Device != "" {
		where, values = where+` AND device = ?`, append(values, whose.Device)
	}
	_, err := b.update(ctx, change{event: "revoked", by: by, set: `state = 'revoked'`, where: where, values: values})
	return err
}

// Expire marks what is over. Nothing depends on when it runs: a grant that is
// over is refused all the same.
func (b *Broker) Expire(ctx context.Context) error {
	_, err := b.update(ctx, change{event: "expired", by: nobody, set: `state = 'expired'`, where: `state IN (` + openStates + `) AND ends <= ?`, values: []any{b.Now().Unix()}})
	return err
}

func (b *Broker) administers(ctx context.Context, caller *identity.Caller) (bool, error) {
	if caller == nil {
		return false, nil
	}
	return b.Administers(ctx, caller)
}

// own finds a grant for who asked for it.
func (b *Broker) own(ctx context.Context, caller *identity.Caller, id string) (*Grant, error) {
	g, err := b.find(ctx, id)
	if err != nil {
		return nil, err
	}
	if !g.holder().is(caller) {
		return nil, errUnknown
	}
	return g, nil
}

func (b *Broker) verify(ctx context.Context, step Step) error {
	if b.Verify == nil {
		return refuse("nothing here can check a second factor")
	}
	if err := b.Verify(ctx, step); err != nil {
		return refuse("the second factor: %w", err)
	}
	return nil
}

// step makes a change to one grant, and gives the grant after it. Where another
// step was first, it says what the grant is now.
func (b *Broker) step(ctx context.Context, g *Grant, from State, c change) (*Grant, error) {
	changed, err := b.update(ctx, c)
	if err != nil {
		return nil, err
	}
	after, err := b.find(ctx, g.ID)
	if err != nil {
		return nil, err
	}
	if changed == 0 {
		if err := after.in(from); err != nil {
			return nil, err
		}
		return nil, refuse("somebody else was first")
	}
	return after, nil
}
