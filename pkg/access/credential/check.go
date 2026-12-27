package credential

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
)

// Count is how many are true.
func Count(present ...bool) (n int) {
	for _, there := range present {
		if there {
			n++
		}
	}
	return n
}

// Blank reports the names of required fields that are empty. Each name is
// followed by its value.
func Blank(fields ...string) error {
	var errs []error
	for i := 0; i < len(fields); i += 2 {
		if strings.TrimSpace(fields[i+1]) == "" {
			errs = append(errs, fmt.Errorf("%s is required", fields[i]))
		}
	}
	return errors.Join(errs...)
}

// List is a field that has to name each of its values.
type List struct {
	Field  string
	Values []string
	Valid  func(string) bool
	// Want completes "is not".
	Want string
}

// Check refuses a list that is empty, or has an entry that is not valid.
func (l List) Check() error {
	if len(l.Values) == 0 {
		return fmt.Errorf("%s is required: name each, since leaving it out must not mean all", l.Field)
	}
	for _, value := range l.Values {
		if !l.Valid(value) {
			return fmt.Errorf("%s: %q is not %s", l.Field, value, l.Want)
		}
	}
	return nil
}

// Known refuses a value that is not one of values.
func Known[T ~string](field string, value T, values ...T) error {
	var names []string
	for _, candidate := range values {
		if value == candidate {
			return nil
		}
		names = append(names, string(candidate))
	}
	return fmt.Errorf("%s %q is not one of %s", field, value, strings.Join(names, ", "))
}

// Glob reports whether a value is a pattern of path.Match.
func Glob(value string) bool {
	_, err := path.Match(value, "")
	return err == nil && strings.TrimSpace(value) != ""
}

// HTTPS reports whether a value is an https address.
func HTTPS(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "https" && u.Host != ""
}
