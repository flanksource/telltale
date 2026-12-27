package signin

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Schema creates the tables, where they are not there yet.
//
//go:embed schema.sql
var Schema string

// Each statement stands by itself, since D1 has no transactions that a program
// can look into. What may happen only once is an UPDATE or DELETE that changes
// a row for one caller alone: D1 and SQLite write one at a time.

// signIn is a sign-in under way.
type signIn struct {
	client, redirect, state, challenge, server, key string
	refreshes                                       bool
}

func (s *Server) begin(ctx context.Context, id string, in signIn) error {
	if err := s.sweep(ctx); err != nil {
		return err
	}
	expires := s.Now().Add(signInLifetime).Unix()
	if err := s.bind(ctx, hash(id), in.key, expires); err != nil {
		return err
	}
	_, err := s.Database.ExecContext(ctx, `INSERT INTO sign_ins (id, client, redirect_uri, state, challenge, server, refreshes, expires) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		hash(id), in.client, in.redirect, in.state, in.challenge, in.server, number(in.refreshes), expires)
	return err
}

// bind keeps the key that a sign-in or a grant is for, before either is there:
// one without its key is worth nothing. These have a table of their own, which
// a server that binds nothing does not need.
func (s *Server) bind(ctx context.Context, id, key string, expires int64) error {
	if s.Proof == nil {
		return nil
	}
	_, err := s.Database.ExecContext(ctx, `INSERT INTO device_keys (id, key, expires) VALUES (?, ?, ?)`, id, key, expires)
	return err
}

// keyOf is the key of a sign-in or a grant, or "" when it has none.
func (s *Server) keyOf(ctx context.Context, id string) (key string, err error) {
	err = s.Database.QueryRowContext(ctx, `SELECT key FROM device_keys WHERE id = ?`, id).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return key, err
}

// sweep deletes what has expired.
func (s *Server) sweep(ctx context.Context) error {
	tables := []string{"sign_ins", "tokens", "grants"}
	if s.Proof != nil {
		tables = append(tables, "device_keys")
	}
	for _, table := range tables {
		if _, err := s.Database.ExecContext(ctx, `DELETE FROM `+table+` WHERE expires <= ?`, s.Now().Unix()); err != nil {
			return err
		}
	}
	return nil
}

// under finds a sign-in under way, approved or not yet. It is nil when there is
// none.
func (s *Server) under(ctx context.Context, id string, approved bool) (*signIn, error) {
	var in signIn
	err := s.Database.QueryRowContext(ctx, `SELECT client, redirect_uri, state, challenge, server, refreshes FROM sign_ins WHERE id = ? AND approved = ? AND expires > ?`,
		hash(id), number(approved), s.Now().Unix()).Scan(&in.client, &in.redirect, &in.state, &in.challenge, &in.server, &in.refreshes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || s.Proof == nil {
		return &in, err
	}
	if in.key, err = s.keyOf(ctx, hash(id)); err == nil && in.key == "" {
		return nil, nil
	}
	return &in, err
}

// approved marks a sign-in, and done ends it. Each works once.
func (s *Server) approved(ctx context.Context, id string) (bool, error) {
	return s.once(ctx, `UPDATE sign_ins SET approved = 1 WHERE id = ? AND approved = 0`, hash(id))
}

func (s *Server) done(ctx context.Context, id string) (bool, error) {
	return s.once(ctx, `DELETE FROM sign_ins WHERE id = ?`, hash(id))
}

func (s *Server) once(ctx context.Context, statement string, values ...any) (bool, error) {
	result, err := s.Database.ExecContext(ctx, statement, values...)
	if err != nil {
		return false, err
	}
	changed, err := result.RowsAffected()
	return changed == 1, err
}

// grant is what a person allowed a client.
type grant struct {
	id, issuer, subject, claims, client, server, key string
	refreshes                                        bool
	expires                                          int64
}

func (g grant) caller() (*identity.Caller, error) {
	caller := &identity.Caller{Provider: g.issuer, Subject: g.subject, Client: g.client, Key: g.key, Claims: jwt.MapClaims{}}
	if err := json.Unmarshal([]byte(g.claims), &caller.Claims); err != nil {
		return nil, errors.New("the claims of the grant cannot be read")
	}
	return caller, nil
}

// protocol are the claims that say something of a token and not of a person.
var protocol = []string{"iss", "aud", "azp", "exp", "iat", "nbf", "nonce", "at_hash", "c_hash", "jti", "sid"}

const maxClaims = 16 << 10

// allow keeps that a person signed in for a client. It gives the code for the
// client to get its tokens with.
func (s *Server) allow(ctx context.Context, caller *identity.Caller, in signIn) (string, error) {
	kept := map[string]any{}
	for name, value := range caller.Claims {
		kept[name] = value
	}
	for _, name := range protocol {
		delete(kept, name)
	}
	if s.Groups != nil {
		delete(kept, groupsClaim)
	}
	claims, err := json.Marshal(kept, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	if len(claims) > maxClaims {
		return "", fmt.Errorf("the token of %s has more than %d bytes of claims", caller.Provider, maxClaims)
	}
	now := s.Now()
	id, ends := hash(secret("")), now.Add(s.Lifetime).Unix()
	if err := s.bind(ctx, id, in.key, ends); err != nil {
		return "", err
	}
	if _, err := s.Database.ExecContext(ctx, `INSERT INTO grants (id, issuer, subject, claims, client, server, refreshes, created, expires) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, caller.Provider, caller.Subject, string(claims), in.client, in.server, number(in.refreshes), now.Unix(), ends); err != nil {
		return "", err
	}
	code := secret("")
	_, err = s.Database.ExecContext(ctx, `INSERT INTO tokens (hash, grant_id, kind, redirect_uri, challenge, expires) VALUES (?, ?, ?, ?, ?, ?)`,
		hash(code), id, kindCode, in.redirect, in.challenge, now.Add(codeLifetime).Unix())
	return code, err
}

const (
	kindCode    = "code"
	kindAccess  = "access"
	kindRefresh = "refresh"
)

// token is a code or a token, with the grant that it is of.
type token struct {
	hash, redirect, challenge string
	used                      bool
	expires                   int64
	grant                     grant
}

// find is the token of a kind, whether or not it is still good, or nil. It is
// also nil once its grant has ended.
func (s *Server) find(ctx context.Context, kind, value string) (*token, error) {
	t := token{hash: hash(value)}
	g := &t.grant
	err := s.Database.QueryRowContext(ctx, `SELECT t.redirect_uri, t.challenge, t.used, t.expires, g.id, g.issuer, g.subject, g.claims, g.client, g.server, g.refreshes, g.expires AS ends
FROM tokens t JOIN grants g ON g.id = t.grant_id WHERE t.hash = ? AND t.kind = ?`, t.hash, kind).
		Scan(&t.redirect, &t.challenge, &t.used, &t.expires, &g.id, &g.issuer, &g.subject, &g.claims, &g.client, &g.server, &g.refreshes, &g.expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || s.Proof == nil {
		return &t, err
	}
	if g.key, err = s.keyOf(ctx, g.id); err == nil && g.key == "" {
		return nil, nil
	}
	return &t, err
}

// use marks a code or a refresh token. It is false when somebody was first.
func (s *Server) use(ctx context.Context, t *token) (bool, error) {
	return s.once(ctx, `UPDATE tokens SET used = 1 WHERE hash = ? AND used = 0`, t.hash)
}

// end takes a grant back, and with it all its tokens.
func (s *Server) end(ctx context.Context, g grant) error {
	_, err := s.Database.ExecContext(ctx, `DELETE FROM grants WHERE id = ?`, g.id)
	_, err2 := s.Database.ExecContext(ctx, `DELETE FROM tokens WHERE grant_id = ?`, g.id)
	if s.Proof != nil {
		_, err3 := s.Database.ExecContext(ctx, `DELETE FROM device_keys WHERE id = ?`, g.id)
		err2 = errors.Join(err2, err3)
	}
	return errors.Join(err, err2)
}

// issue keeps new tokens of a grant, none of which outlives it.
func (s *Server) issue(ctx context.Context, g grant) (access, refresh string, seconds int64, err error) {
	now := s.Now()
	expires := min(now.Add(accessLifetime).Unix(), g.expires)
	access = secret(tokenPrefix + "access_")
	statement, values := `INSERT INTO tokens (hash, grant_id, kind, expires) VALUES (?, ?, ?, ?)`, []any{hash(access), g.id, kindAccess, expires}
	if g.refreshes {
		refresh = secret(tokenPrefix + "refresh_")
		statement, values = statement+`, (?, ?, ?, ?)`, append(values, hash(refresh), g.id, kindRefresh, g.expires)
	}
	_, err = s.Database.ExecContext(ctx, statement, values...)
	return access, refresh, expires - now.Unix(), err
}

// number is a boolean as SQLite keeps it.
func number(value bool) int64 {
	if value {
		return 1
	}
	return 0
}
