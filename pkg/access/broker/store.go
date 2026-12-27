package broker

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Schema creates the tables and their triggers, where they are not there yet.
//
//go:embed schema.sql
var Schema string

const maxClaims = 16 << 10

// change is what a step does to a grant. Each is one UPDATE that names the
// state it starts from, so of two that race only one finds it.
type change struct {
	event string
	by    *identity.Caller
	rules []string
	set   string
	where string
	// values are those of set and then of where.
	values []any
}

// nobody makes the changes that only time does.
var nobody = &identity.Caller{Provider: "telltale"}

func (b *Broker) insert(ctx context.Context, g *Grant, rules []string) error {
	claims, err := json.Marshal(map[string]any(g.Requester.Claims), json.Deterministic(true))
	if err != nil {
		return fmt.Errorf("the claims of the requester: %w", err)
	}
	if len(claims) > maxClaims {
		return refuse("the token of %s has more than %d bytes of claims", g.Requester.Provider, maxClaims)
	}
	_, err = b.Database.ExecContext(ctx, `INSERT INTO access_grants
(id, policy, role, digest, issuer, subject, client, claims, device, access, reason, seconds, state, confirms, approves, created, ends, event, event_at, event_issuer, event_subject, event_rules)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'requested', ?, ?, ?, ?)`,
		g.ID, g.Policy, g.Role, g.digest, g.Requester.Provider, g.Requester.Subject, g.Requester.Client, string(claims), g.Device, string(g.Access), g.Reason,
		int64(g.Duration/time.Second), string(g.State), number(g.Confirms), number(g.Approves), g.Created.Unix(), g.Ends.Unix(),
		g.Created.Unix(), g.Requester.Provider, g.Requester.Subject, strings.Join(rules, " "))
	return err
}

// statement is the UPDATE of a change, and its values.
func (b *Broker) statement(c change) (string, []any) {
	set := "event = ?, event_at = ?, event_issuer = ?, event_subject = ?, event_rules = ?"
	values := []any{c.event, b.Now().Unix(), c.by.Provider, c.by.Subject, strings.Join(c.rules, " ")}
	if c.set != "" {
		set += ", " + c.set
	}
	return `UPDATE access_grants SET ` + set + ` WHERE ` + c.where, append(values, c.values...)
}

// update makes a change, and says of how many grants. D1 may count the rows
// that a trigger adds, so for one grant more than none means that it was made.
func (b *Broker) update(ctx context.Context, c change) (int64, error) {
	statement, values := b.statement(c)
	result, err := b.Database.ExecContext(ctx, statement, values...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const columns = `id, policy, role, digest, issuer, subject, client, claims, device, access, reason, seconds, state, confirms, confirmed, approves, approved, approver_issuer, approver_subject, created, ends`

// scan reads a grant as it is now, also when nothing has marked it expired.
func (b *Broker) scan(row interface{ Scan(...any) error }) (*Grant, error) {
	g := &Grant{Requester: &identity.Caller{Claims: jwt.MapClaims{}}}
	var claims, way, state string
	var seconds, confirms, confirmed, approves, approved, created, ends int64
	if err := row.Scan(&g.ID, &g.Policy, &g.Role, &g.digest, &g.Requester.Provider, &g.Requester.Subject, &g.Requester.Client, &claims, &g.Device, &way, &g.Reason,
		&seconds, &state, &confirms, &confirmed, &approves, &approved, &g.Approver.Issuer, &g.Approver.Subject, &created, &ends); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(claims), &g.Requester.Claims); err != nil {
		return nil, errors.New("the claims of the grant cannot be read")
	}
	g.Access, g.State, g.Duration = credential.Access(way), State(state), time.Duration(seconds)*time.Second
	g.Confirms, g.Confirmed, g.Approves, g.Approved = confirms != 0, confirmed != 0, approves != 0, approved != 0
	g.Created, g.Ends = time.Unix(created, 0), time.Unix(ends, 0)
	if g.open() && !b.Now().Before(g.Ends) {
		g.State = Expired
	}
	return g, nil
}

func (b *Broker) find(ctx context.Context, id string) (*Grant, error) {
	g, err := b.scan(b.Database.QueryRowContext(ctx, `SELECT `+columns+` FROM access_grants WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errUnknown
	}
	return g, err
}

// Ready reads the tables.
func (b *Broker) Ready(ctx context.Context) error {
	for _, table := range []string{"access_grants", "access_events", "access_revocations", "access_proofs"} {
		var rows int
		if err := b.Database.QueryRowContext(ctx, "SELECT count(*) FROM (SELECT 1 FROM "+table+" LIMIT 1)").Scan(&rows); err != nil {
			return fmt.Errorf("the table %s: %w", table, err)
		}
	}
	return nil
}

// Held are the open grants and requests of a caller, the newest first.
func (b *Broker) Held(ctx context.Context, caller *identity.Caller) ([]Grant, error) {
	return b.opened(ctx, `issuer = ? AND subject = ?`, caller.Provider, caller.Subject)
}

func (b *Broker) opened(ctx context.Context, where string, values ...any) ([]Grant, error) {
	return b.read(ctx, `SELECT `+columns+` FROM access_grants WHERE `+where+` AND state IN (`+openStates+`) AND ends > ? ORDER BY created DESC, id`, append(values, b.Now().Unix())...)
}

// read is every grant that a statement gives the columns of.
func (b *Broker) read(ctx context.Context, statement string, values ...any) ([]Grant, error) {
	rows, err := b.Database.QueryContext(ctx, statement, values...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var grants []Grant
	for rows.Next() {
		g, err := b.scan(rows)
		if err != nil {
			return nil, err
		}
		grants = append(grants, *g)
	}
	return grants, rows.Err()
}

// Event is one line of the record: who did what to a grant, and the ids of the
// Cedar rules that allowed it.
type Event struct {
	Event   string    `json:"event"`
	At      time.Time `json:"at"`
	Issuer  string    `json:"issuer"`
	Subject string    `json:"subject,omitempty"`
	Rules   []string  `json:"rules,omitempty"`
	State   State     `json:"state"`
	Ends    time.Time `json:"ends"`
}

// History is the record of a grant, the oldest first. Who may read it is for
// the caller to decide.
func (b *Broker) History(ctx context.Context, id string) ([]Event, error) {
	rows, err := b.Database.QueryContext(ctx, `SELECT event, at, issuer, subject, rules, state, ends FROM access_events WHERE grant_id = ? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var history []Event
	for rows.Next() {
		var e Event
		var rules, state string
		var at, ends int64
		if err := rows.Scan(&e.Event, &at, &e.Issuer, &e.Subject, &rules, &state, &ends); err != nil {
			return nil, err
		}
		e.At, e.Ends, e.Rules, e.State = time.Unix(at, 0), time.Unix(ends, 0), strings.Fields(rules), State(state)
		history = append(history, e)
	}
	return history, rows.Err()
}

// number is a boolean as SQLite keeps it.
func number(value bool) int64 {
	if value {
		return 1
	}
	return 0
}
