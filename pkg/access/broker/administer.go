package broker

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Whose is what an administrator means: all of a person or workload, by their
// email or subject, all of a device, or with both what the one has on the other.
type Whose struct {
	Person string `json:"person,omitempty"`
	Device string `json:"device,omitempty"`
}

// where picks rows that have a subject and claims. onDevice picks those of a
// device.
func (w Whose) where(onDevice string) (string, []any) {
	where, values := "1 = 1", []any(nil)
	if w.Person != "" {
		where, values = where+` AND (subject = ? OR lower(json_extract(claims, '$.email')) = lower(?))`, append(values, w.Person, w.Person)
	}
	if w.Device != "" {
		where, values = where+` AND `+onDevice, append(values, w.Device)
	}
	return where, values
}

// Ended is what an administrator ended.
type Ended struct {
	Grants []Grant
	// SignIns are how many, each of one person on one device.
	SignIns int64
}

// Everybodys are the open grants and requests of whom an administrator asks for,
// the newest first. An empty Whose is everybody.
func (b *Broker) Everybodys(ctx context.Context, by *identity.Caller, whose Whose) ([]Grant, error) {
	if err := b.administrator(ctx, by); err != nil {
		return nil, err
	}
	where, values := whose.where(`device = ?`)
	return b.opened(ctx, where, values...)
}

// RevokeAll ends the sign-ins of a person or a device, and then all that they
// hold: the other way round, they could ask again in between. Where one fails, the
// other ends all the same. Neither does without a record of who did it.
func (b *Broker) RevokeAll(ctx context.Context, by *identity.Caller, whose Whose) (*Ended, error) {
	if err := b.administrator(ctx, by); err != nil {
		return nil, err
	}
	if whose == (Whose{}) {
		return nil, refuse("say whose grants to end")
	}
	if _, err := b.Database.ExecContext(ctx, `INSERT INTO access_revocations (at, issuer, subject, person, device) VALUES (?, ?, ?, ?, ?)`,
		b.Now().Unix(), by.Provider, by.Subject, whose.Person, whose.Device); err != nil {
		return nil, fmt.Errorf("record the revocation: %w", err)
	}
	signIns, failed := b.signOut(ctx, whose)
	if failed != nil {
		failed = fmt.Errorf("end the sign-ins: %w", failed)
	}
	// One statement, so that none asked for meanwhile is left out.
	where, values := whose.where(`device = ?`)
	statement, values := b.statement(change{event: "revoked", by: by, set: `state = 'revoked'`, where: `state IN (` + openStates + `) AND ` + where, values: values})
	grants, err := b.read(ctx, statement+` RETURNING `+columns, values...)
	if err != nil {
		err = fmt.Errorf("end the grants: %w", err)
	}
	if err := errors.Join(failed, err); err != nil {
		return nil, err
	}
	return &Ended{Grants: grants, SignIns: signIns}, nil
}

// signOut deletes the rows of pkg/proxy/signin that no token is good without, not
// even one to refresh with.
func (b *Broker) signOut(ctx context.Context, whose Whose) (int64, error) {
	where, values := whose.where(`id IN (SELECT id FROM device_keys WHERE key = ?)`)
	result, err := b.Database.ExecContext(ctx, `DELETE FROM grants WHERE `+where, values...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (b *Broker) administrator(ctx context.Context, by *identity.Caller) error {
	administers, err := b.administers(ctx, by)
	if err == nil && !administers {
		err = refuse("only an administrator of the policies can see or end what others have")
	}
	return err
}

// Usable reports whether the role of a grant is still what was asked for, and
// whether the grant opens anything. One whose role has changed does not.
func (b *Broker) Usable(ctx context.Context, g *Grant) (matches, opens bool, err error) {
	_, role, err := b.current(ctx, g)
	if errors.Is(err, ErrRefused) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, b.Opens != nil && slices.Contains(b.Opens(role), g.Access), nil
}
