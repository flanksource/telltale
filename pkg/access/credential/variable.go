package credential

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var (
	variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// steering are variables that decide what a command runs, and not what it is
	// given.
	steering         = []string{"PATH", "HOME", "SHELL", "IFS", "ENV", "BASH_ENV", "PS4", "NODE_OPTIONS", "PYTHONPATH", "PYTHONSTARTUP", "PERL5LIB", "PERL5OPT", "RUBYOPT", "RUBYLIB", "JAVA_TOOL_OPTIONS"}
	steeringPrefixes = []string{"LD_", "DYLD_", "GIT_"}
)

// CheckVariable refuses a name that no credential can have.
func CheckVariable(name string) error {
	if !variableName.MatchString(name) {
		return fmt.Errorf("%q is not the name of a variable, such as API_TOKEN", name)
	}
	upper := strings.ToUpper(name)
	if slices.Contains(steering, upper) || slices.ContainsFunc(steeringPrefixes, func(prefix string) bool { return strings.HasPrefix(upper, prefix) }) {
		return fmt.Errorf("the variable %s decides what a command runs, so it cannot have a credential: use another, such as API_TOKEN", name)
	}
	return nil
}

// Variable is what somebody named for the credential of a role that has no name
// of its own.
func (o Options) Variable(role string) (string, error) {
	name := o.Variables[role]
	if name == "" {
		return "", fmt.Errorf("say which variable gets the credential of %s, such as --variable %s=API_TOKEN", role, role)
	}
	return name, nil
}

// Single refuses several credentials of a type whose tools read one variable.
func Single(issued []Issued, tools string) error {
	if len(issued) == 1 {
		return nil
	}
	names := make([]string, len(issued))
	for i, one := range issued {
		names[i] = one.Role
	}
	return fmt.Errorf("%s can use one credential at a time, not those of %s: run a command for each, or use one role that covers what you need", tools, strings.Join(names, " and "))
}
