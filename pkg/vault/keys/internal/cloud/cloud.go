// Package cloud opens the key services that commons-db has connections for.
package cloud

import (
	"context"
	"errors"
	"fmt"

	"github.com/flanksource/commons-db/connection"
	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/secret/keeper"
)

// Connection is one to a key service.
type Connection interface {
	// Populate looks up its credentials.
	Populate(connection.ConnectionContext) error
	SecretKeeper(dbcontext.Context) (keeper.Keeper, error)
}

// Validate checks what every key service needs.
func Validate(keyID string) error {
	if keyID == "" {
		return errors.New("it needs a keyID")
	}
	return nil
}

// Open looks up the credentials, and then gives the key.
func Open(ctx context.Context, keyID string, c Connection) (keeper.Keeper, error) {
	db := dbcontext.NewContext(ctx)
	if err := c.Populate(db); err != nil {
		return nil, fmt.Errorf("key %s: %w", keyID, err)
	}
	return c.SecretKeeper(db)
}
