package cedar

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	cedargo "github.com/cedar-policy/cedar-go"
	"github.com/cedar-policy/cedar-go/x/exp/ast"
	"github.com/cedar-policy/cedar-go/x/exp/schema"
	"github.com/cedar-policy/cedar-go/x/exp/schema/validate"
)

// Schema is what policies can say: the actions there are, and what is known of
// callers, resources and requests.
type Schema struct{ validator *validate.Validator }

// NewSchema reads a schema in Cedar's own language.
func NewSchema(document []byte) (*Schema, error) {
	var written schema.Schema
	if err := written.UnmarshalCedar(document); err != nil {
		return nil, fmt.Errorf("read the Cedar schema: %w", err)
	}
	resolved, err := written.Resolve()
	if err != nil {
		return nil, fmt.Errorf("resolve the Cedar schema: %w", err)
	}
	return &Schema{validate.New(resolved)}, nil
}

// Check refuses policies that do not fit: an action that does not exist, a
// field that a request does not have, or an optional one read without asking
// for it with "has". A mistyped forbid would otherwise forbid nothing.
func (s *Schema) Check(policies *Policies) error {
	var errs []error
	for _, id := range policies.ids() {
		if err := s.validator.Policy(string(id), (*ast.Policy)(policies.set.Get(id).AST())); err != nil {
			errs = append(errs, fmt.Errorf("@id %q: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// Entities are those that any rule names, in its scope or its conditions.
func (p *Policies) Entities() ([]cedargo.EntityUID, error) {
	var found []cedargo.EntityUID
	for _, id := range p.ids() {
		text, err := p.set.Get(id).MarshalJSON()
		if err != nil {
			return nil, fmt.Errorf("@id %q: %w", id, err)
		}
		var rule any
		if err := json.Unmarshal(text, &rule); err != nil {
			return nil, fmt.Errorf("@id %q: %w", id, err)
		}
		found = append(found, entitiesIn(rule)...)
	}
	return found, nil
}

// entitiesIn finds each {"type": ..., "id": ...} of a policy in Cedar's JSON.
func entitiesIn(value any) []cedargo.EntityUID {
	var found []cedargo.EntityUID
	switch value := value.(type) {
	case []any:
		for _, inner := range value {
			found = append(found, entitiesIn(inner)...)
		}
	case map[string]any:
		kind, typed := value["type"].(string)
		id, named := value["id"].(string)
		if typed && named && len(value) == 2 {
			return []cedargo.EntityUID{cedargo.NewEntityUID(cedargo.EntityType(kind), cedargo.String(id))}
		}
		for _, inner := range value {
			found = append(found, entitiesIn(inner)...)
		}
	}
	return found
}

func (p *Policies) ids() []cedargo.PolicyID {
	var ids []cedargo.PolicyID
	for id := range p.set.All() {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
