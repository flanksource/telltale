package policy

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Principal matches a verified caller. All non-empty fields inside one
// Principal must match (AND); one of several has to match (OR).
type Principal struct {
	// Provider names an auth.oidc entry (by its name, or issuer when unnamed).
	Provider string `json:"provider,omitempty" clicky:"title=Provider,desc=OIDC provider name or issuer from spec.proxy.http[].auth.oidc"`
	// Subject matches the caller's subject (exact or path.Match glob).
	Subject string `json:"subject,omitempty" clicky:"title=Subject,desc=Subject exact value or glob"`
	// Claims requires each named JWT claim to match its glob value.
	Claims map[string]string `json:"claims,omitempty" clicky:"title=Claims,desc=JWT claim values (exact or glob) the caller's token must carry"`
	// AnyAuthenticated explicitly matches any caller verified by auth.oidc.
	AnyAuthenticated bool `json:"anyAuthenticated,omitempty" clicky:"title=Any authenticated,desc=Explicitly match any caller authenticated by auth.oidc"`
}

// Validate is the static check of a matcher.
func (p Principal) Validate() error {
	var errs []error
	if p.Provider == "" && p.Subject == "" && len(p.Claims) == 0 && !p.AnyAuthenticated {
		return errors.New("principal must specify at least one selector (provider, subject, claims, or anyAuthenticated)")
	}
	if p.AnyAuthenticated && (p.Subject != "" || len(p.Claims) > 0) {
		errs = append(errs, errors.New("anyAuthenticated cannot be combined with subject or claims"))
	}
	if p.Subject != "" {
		errs = append(errs, validateGlob("subject", p.Subject))
	}
	for claim, pattern := range p.Claims {
		if strings.TrimSpace(claim) == "" {
			errs = append(errs, errors.New("claims key must not be blank"))
		}
		errs = append(errs, validateGlob("claims."+claim, pattern))
	}
	return errors.Join(errs...)
}

func validateGlob(field, pattern string) error {
	if strings.TrimSpace(pattern) == "" {
		return fmt.Errorf("%s must not be blank", field)
	}
	if _, err := path.Match(pattern, ""); err != nil {
		return fmt.Errorf("%s %q is not a valid glob: %w", field, pattern, err)
	}
	return nil
}

// Matches reports whether caller satisfies every field set on p.
func (p Principal) Matches(caller *identity.Caller) bool {
	if caller == nil {
		return false
	}
	if p.AnyAuthenticated {
		return p.Provider == "" || caller.Provider == p.Provider
	}
	if p.Provider != "" && caller.Provider != p.Provider {
		return false
	}
	if p.Subject != "" && !globMatch(p.Subject, caller.Subject) {
		return false
	}
	for claim, pattern := range p.Claims {
		if !claimMatches(caller.Claims, claim, pattern) {
			return false
		}
	}
	return true
}

func claimMatches(claims map[string]any, key, pattern string) bool {
	if claims == nil {
		return false
	}
	val, ok := claims[key]
	if !ok {
		return false
	}
	switch typed := val.(type) {
	case string:
		return globMatch(pattern, typed)
	case []string:
		return slices.ContainsFunc(typed, func(item string) bool { return globMatch(pattern, item) })
	case []any:
		return slices.ContainsFunc(typed, func(item any) bool {
			s, ok := item.(string)
			return ok && globMatch(pattern, s)
		})
	default:
		return globMatch(pattern, fmt.Sprint(typed))
	}
}

func globMatch(pattern, value string) bool {
	ok, err := path.Match(pattern, value)
	return err == nil && ok
}
