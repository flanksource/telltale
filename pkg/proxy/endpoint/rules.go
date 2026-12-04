package endpoint

import (
	"errors"
	"fmt"
	"strings"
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

// SplitAction is an action's target and verb, split at its last colon. An
// action without a colon is a bare operation, such as pulls/create: its
// target is empty, meaning every target of the endpoint.
func SplitAction(action string) (target, verb string, ok bool) {
	i := strings.LastIndex(action, ":")
	if i < 0 {
		return "", action, strings.TrimSpace(action) != ""
	}
	if i == 0 || i == len(action)-1 {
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
				errs = append(errs, fmt.Errorf("%s: action %q is not <target>:<verb> or an operation", label, action))
			}
		}
	}
	return errors.Join(errs...)
}
