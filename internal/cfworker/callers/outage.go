//go:build js && wasm

package callers

import (
	"context"
	"database/sql/driver"
	"errors"
)

// ErrOutage is when who calls could not be looked up. Any other error of a caller
// says that their token is not good.
var ErrOutage = errors.New("looking up the caller failed")

type outage struct{ error }

func (o outage) Unwrap() error        { return o.error }
func (o outage) Is(target error) bool { return target == ErrOutage }

// away makes err an ErrOutage, and says nothing more.
func away(err error) error {
	if err == nil {
		return nil
	}
	return outage{err}
}

// storage is D1, each of whose errors is an ErrOutage: the sign-in passes them on
// as they are.
type storage struct{ driver.Connector }

func (s storage) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := s.Connector.Connect(ctx)
	if err != nil {
		return nil, away(err)
	}
	return connection{conn}, nil
}

type connection struct{ driver.Conn }

func (c connection) Prepare(query string) (driver.Stmt, error) {
	prepared, err := c.Conn.Prepare(query)
	if err != nil {
		return nil, away(err)
	}
	return statement{prepared}, nil
}

type statement struct{ driver.Stmt }

func (s statement) ExecContext(ctx context.Context, values []driver.NamedValue) (driver.Result, error) {
	result, err := s.Stmt.(driver.StmtExecContext).ExecContext(ctx, values)
	return result, away(err)
}

func (s statement) QueryContext(ctx context.Context, values []driver.NamedValue) (driver.Rows, error) {
	rows, err := s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, values)
	return rows, away(err)
}
