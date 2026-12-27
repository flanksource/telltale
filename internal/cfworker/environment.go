//go:build js && wasm

package cfworker

import (
	"database/sql/driver"

	"github.com/syumai/workers-go/cloudflare"
	"github.com/syumai/workers-go/cloudflare/d1"

	"github.com/flanksource/telltale/internal/callers"
)

// Environment is the Worker's: its bindings, and DB as the database.
func Environment() *callers.Environment {
	return &callers.Environment{
		Setting: cloudflare.Getenv, Secret: Secret, Value: Value,
		Has:       func(name string) bool { return !cloudflare.GetBinding(name).IsUndefined() },
		Database:  func() (driver.Connector, error) { return d1.OpenConnector("DB") },
		Documents: Keys{}, Outside: Outside{}, Log: Log[any],
	}
}
