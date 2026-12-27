package sql

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/flanksource/commons-db/query/sqltext"
)

// StatementType is a type reported by the SQL statement classifier.
type StatementType sqltext.StatementType

func (StatementType) JSONSchema() map[string]any {
	return map[string]any{"type": "string", "enum": sqltext.StatementTypes}
}

// StatementFilters select SQL rows before the capture stores or summarizes them.
type StatementFilters struct {
	Tables []string        `json:"tables,omitempty" clicky:"title=Tables,desc=Keep statements that name any of these tables. Use unqualified names such as orders. Matching is case insensitive."`
	Types  []StatementType `json:"types,omitempty" clicky:"title=Statement types,desc=Keep statements of any selected type"`
}

func (f StatementFilters) validateFilters() error {
	for _, table := range f.Tables {
		if strings.TrimSpace(table) == "" {
			return errors.New("tables must not include a blank name")
		}
	}
	for _, kind := range f.Types {
		if !slices.Contains(sqltext.StatementTypes, sqltext.StatementType(kind)) {
			return fmt.Errorf("types contains unknown statement type %q. Choose from %v", kind, sqltext.StatementTypes)
		}
	}
	return nil
}

func (f StatementFilters) matches(row StatementRow) bool {
	if len(f.Types) > 0 && !slices.Contains(f.Types, StatementType(row.Op)) {
		return false
	}
	return len(f.Tables) == 0 || slices.ContainsFunc(f.Tables, func(name string) bool {
		return slices.ContainsFunc(row.Tables, func(table string) bool {
			return strings.EqualFold(strings.TrimSpace(name), table)
		})
	})
}
