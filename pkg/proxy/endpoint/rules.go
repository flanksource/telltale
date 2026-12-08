package endpoint

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// InjectMode is when an endpoint authenticates a request with its
// connection's credential.
type InjectMode string

const (
	// InjectPlaceholder authenticates only a request carrying the endpoint's
	// placeholder in the credential header.
	InjectPlaceholder InjectMode = "placeholder"
	// InjectAdd also authenticates a request that carries no credential.
	InjectAdd InjectMode = "add"
	// InjectReplace authenticates every request, overwriting its credential.
	InjectReplace InjectMode = "replace"
)

type Inject struct {
	Mode InjectMode `json:"mode,omitempty"`
}

func (i Inject) validate() error {
	switch i.Mode {
	case "", InjectPlaceholder, InjectAdd, InjectReplace:
		return nil
	}
	return fmt.Errorf("inject.mode %q is not placeholder, add or replace", i.Mode)
}

// ValidatePlaceholder is what a proxy that swaps placeholders refuses of an
// endpoint's: none where the inject mode needs one, or one with whitespace.
func (p Policy) ValidatePlaceholder() error {
	if p.Placeholder == "" {
		if p.Inject.Mode == "" || p.Inject.Mode == InjectPlaceholder {
			return errors.New("placeholder is required with inject.mode placeholder: the value a client sends in place of the credential")
		}
		return nil
	}
	if strings.ContainsFunc(p.Placeholder, unicode.IsSpace) {
		return fmt.Errorf("placeholder %q contains whitespace", p.Placeholder)
	}
	return nil
}

// ValidatePlaceholders refuses endpoints of one proxy whose placeholders
// could be mistaken for each other: a placeholder names its endpoint, and
// one found inside another would be refused as exfiltration.
func ValidatePlaceholders(policies []Policy) error {
	var errs []error
	for i, a := range policies {
		for _, b := range policies[i+1:] {
			if a.Placeholder == "" || b.Placeholder == "" {
				continue
			}
			if strings.Contains(a.Placeholder, b.Placeholder) || strings.Contains(b.Placeholder, a.Placeholder) {
				errs = append(errs, fmt.Errorf("endpoints %s and %s: placeholders %q and %q must differ, neither inside the other", a.Name, b.Name, a.Placeholder, b.Placeholder))
			}
		}
	}
	return errors.Join(errs...)
}

// Effect is whether an EgressPolicy rule permits or forbids its actions.
type Effect string

const (
	Permit Effect = "permit"
	Forbid Effect = "forbid"
)

// SplitAction is an action's target and verb, split at its last colon.
func SplitAction(action string) (target, verb string, ok bool) {
	i := strings.LastIndex(action, ":")
	if i <= 0 || i == len(action)-1 {
		return "", "", false
	}
	return action[:i], action[i+1:], true
}
