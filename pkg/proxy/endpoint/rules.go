package endpoint

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
)

// Principal matches a verified caller by its token's top-level claims, each
// a path.Match glob that the claim, or one element of a list claim, must
// match; all of them must. For example {sub: "system:serviceaccount:sandboxes:*"}
// matches every service account in the sandboxes namespace.
type Principal map[string]string

// Matches reports whether claims satisfy every entry of p.
func (p Principal) Matches(claims map[string]any) bool {
	for name, pattern := range p {
		if !claimMatches(pattern, claims[name]) {
			return false
		}
	}
	return true
}

func claimMatches(pattern string, value any) bool {
	switch value := value.(type) {
	case string:
		ok, err := path.Match(pattern, value)
		return err == nil && ok
	case []any:
		for _, element := range value {
			if claimMatches(pattern, element) {
				return true
			}
		}
	}
	return false
}

func validatePrincipals(principals []Principal) error {
	var errs []error
	for i, principal := range principals {
		if len(principal) == 0 {
			errs = append(errs, fmt.Errorf("principals[%d]: name at least one claim", i))
		}
		for name, pattern := range principal {
			if _, err := path.Match(pattern, ""); err != nil || name == "" || pattern == "" {
				errs = append(errs, fmt.Errorf("principals[%d]: %s: %q is not a glob", i, name, pattern))
			}
		}
	}
	return errors.Join(errs...)
}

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

// Effect is whether a rule permits or forbids its actions.
type Effect string

const (
	Permit Effect = "permit"
	Forbid Effect = "forbid"
)

// Rule permits or forbids actions, each <target>:<verb> in the endpoint's
// connection type's grammar. A request is allowed only when a permit covers
// it and no forbid does.
type Rule struct {
	Name    string   `json:"name,omitempty"`
	Effect  Effect   `json:"effect,omitempty"`
	Actions []string `json:"actions"`
}

// SplitAction is an action's target and verb, split at its last colon.
func SplitAction(action string) (target, verb string, ok bool) {
	i := strings.LastIndex(action, ":")
	if i <= 0 || i == len(action)-1 {
		return "", "", false
	}
	return action[:i], action[i+1:], true
}

func validateRules(rules []Rule) error {
	var errs []error
	names := map[string]bool{}
	for i, rule := range rules {
		label := fmt.Sprintf("rules[%d]", i)
		if rule.Name != "" {
			if names[rule.Name] {
				errs = append(errs, fmt.Errorf("%s: rule name %q is used twice", label, rule.Name))
			}
			names[rule.Name] = true
		}
		if rule.Effect != "" && rule.Effect != Permit && rule.Effect != Forbid {
			errs = append(errs, fmt.Errorf("%s: effect %q is not permit or forbid", label, rule.Effect))
		}
		if len(rule.Actions) == 0 {
			errs = append(errs, fmt.Errorf("%s: actions are required", label))
		}
		for _, action := range rule.Actions {
			if _, _, ok := SplitAction(action); !ok {
				errs = append(errs, fmt.Errorf("%s: action %q is not <target>:<verb>", label, action))
			}
		}
	}
	return errors.Join(errs...)
}
