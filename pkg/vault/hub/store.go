package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	_ "modernc.org/sqlite"

	"github.com/flanksource/telltale/pkg/vault"
)

const schema = `
CREATE TABLE IF NOT EXISTS tenants (ledger TEXT, genesis TEXT, network BLOB NOT NULL, key BLOB NOT NULL, announced BLOB, at INTEGER NOT NULL, PRIMARY KEY (ledger, genesis));
CREATE TABLE IF NOT EXISTS followed (ledger TEXT, genesis TEXT, PRIMARY KEY (ledger, genesis));
CREATE TABLE IF NOT EXISTS heard (id TEXT PRIMARY KEY, at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS drafts (ledger TEXT, genesis TEXT, id TEXT, signed BLOB NOT NULL, at INTEGER NOT NULL, PRIMARY KEY (ledger, genesis, id));
CREATE TABLE IF NOT EXISTS places (ledger TEXT, genesis TEXT, kind TEXT, name TEXT, value TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY (ledger, genesis, kind, name));
CREATE TABLE IF NOT EXISTS sent (ledger TEXT, genesis TEXT, event TEXT, target TEXT, at INTEGER NOT NULL, PRIMARY KEY (ledger, genesis, event, target));
CREATE TABLE IF NOT EXISTS alerts (ledger TEXT, genesis TEXT, id TEXT, body BLOB NOT NULL, at INTEGER NOT NULL, PRIMARY KEY (ledger, genesis, id));
`

// store is a hub's database. Whoever an entry is for is always part of its key,
// so that no organization gets another's.
type store struct{ db *sql.DB }

// who names an organization by what it can't change: the first entry of its
// ledger.
type who struct{ ledger, genesis string }

// place is where something is sent.
type place string

const (
	addresses place = "address"
	webhooks  place = "webhook"
	watches   place = "watch"
)

func openStore(ctx context.Context, path string) (*store, error) {
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &store{db}, nil
}

type kept struct {
	who
	network   *vault.Network
	key       []byte
	announced *vault.Signed
	since     time.Time
	// followed is whether the hub ever read the organization's ledger. From then on
	// only that says who may use it.
	followed bool
}

func (s *store) tenants(ctx context.Context) (all []kept, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ledger, genesis, network, key, announced, at, EXISTS (SELECT 1 FROM followed f WHERE f.ledger = tenants.ledger AND f.genesis = tenants.genesis) FROM tenants`)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var k kept
		var network, announced []byte
		var at int64
		if err := rows.Scan(&k.ledger, &k.genesis, &network, &k.key, &announced, &at, &k.followed); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(network, &k.network); err != nil {
			return nil, err
		}
		if announced != nil {
			if err := json.Unmarshal(announced, &k.announced); err != nil {
				return nil, err
			}
		}
		k.since = time.UnixMilli(at)
		all = append(all, k)
	}
	return all, rows.Err()
}

func (s *store) keepTenant(ctx context.Context, k kept) error {
	network, err := json.Marshal(k.network)
	if err != nil {
		return err
	}
	var announced []byte
	if k.announced != nil {
		if announced, err = json.Marshal(k.announced); err != nil {
			return err
		}
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO tenants VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO UPDATE SET network = excluded.network, announced = excluded.announced, at = excluded.at`, k.ledger, k.genesis, network, k.key, announced, k.since.UnixMilli())
	return err
}

func (s *store) markFollowed(ctx context.Context, of who) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO followed VALUES (?, ?) ON CONFLICT DO NOTHING`, of.ledger, of.genesis)
	return err
}

// first reports whether a statement is heard for the first time. Those that are
// too old to be taken anyway are forgotten.
func (s *store) first(ctx context.Context, id string, at, forget time.Time) (bool, error) {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM heard WHERE at < ?`, forget.UnixMilli()); err != nil {
		return false, err
	}
	return changed(s.db.ExecContext(ctx, `INSERT INTO heard VALUES (?, ?) ON CONFLICT DO NOTHING`, id, at.UnixMilli()))
}

func changed(result sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

type draft struct {
	who
	signed vault.Signed
	at     time.Time
}

func (s *store) drafts(ctx context.Context) (all []draft, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ledger, genesis, signed, at FROM drafts ORDER BY at, id`)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var d draft
		var signed []byte
		var at int64
		if err := rows.Scan(&d.ledger, &d.genesis, &signed, &at); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(signed, &d.signed); err != nil {
			return nil, err
		}
		d.at = time.UnixMilli(at)
		all = append(all, d)
	}
	return all, rows.Err()
}

func (s *store) keepDraft(ctx context.Context, d draft) error {
	signed, err := json.Marshal(d.signed)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO drafts VALUES (?, ?, ?, ?, ?) ON CONFLICT DO UPDATE SET signed = excluded.signed`, d.ledger, d.genesis, d.signed.ID(), signed, d.at.UnixMilli())
	return err
}

func (s *store) dropDraft(ctx context.Context, of who, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM drafts WHERE ledger = ? AND genesis = ? AND id = ?`, of.ledger, of.genesis, id)
	return err
}

// put sets where somebody is told, or takes it away with an empty value, unless
// they said something newer.
func (s *store) put(ctx context.Context, of who, kind place, name, value string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO places VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO UPDATE SET value = excluded.value, at = excluded.at WHERE excluded.at > places.at`, of.ledger, of.genesis, kind, name, value, at.UnixMilli())
	return err
}

// drop takes an address away that nothing answers at, unless it changed.
func (s *store) drop(ctx context.Context, of who, kind place, name, value string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE places SET value = '' WHERE ledger = ? AND genesis = ? AND kind = ? AND name = ? AND value = ?`, of.ledger, of.genesis, kind, name, value)
	return err
}

func (s *store) places(ctx context.Context, of who, kind place) (_ map[string]string, err error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, value FROM places WHERE ledger = ? AND genesis = ? AND kind = ? AND value <> ''`, of.ledger, of.genesis, kind)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	found := map[string]string{}
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return nil, err
		}
		found[name] = value
	}
	return found, rows.Err()
}

func (s *store) wasSent(ctx context.Context, of who, event, target string) (sent bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sent WHERE ledger = ? AND genesis = ? AND event = ? AND target = ?)`, of.ledger, of.genesis, event, target).Scan(&sent)
	return sent, err
}

func (s *store) markSent(ctx context.Context, of who, event, target string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sent VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, of.ledger, of.genesis, event, target, at.UnixMilli())
	return err
}

func (s *store) keepAlert(ctx context.Context, of who, id string, body []byte, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO alerts VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, of.ledger, of.genesis, id, body, at.UnixMilli())
	return err
}

// alerts are those that are not too old, and the others are forgotten.
func (s *store) alerts(ctx context.Context, of who, since time.Time) (_ map[string][]byte, err error) {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM alerts WHERE at < ?`, since.UnixMilli()); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, body FROM alerts WHERE ledger = ? AND genesis = ?`, of.ledger, of.genesis)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	found := map[string][]byte{}
	for rows.Next() {
		var id string
		var body []byte
		if err := rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		found[id] = body
	}
	return found, rows.Err()
}
