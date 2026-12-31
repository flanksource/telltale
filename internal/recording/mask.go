package recording

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	sdk "github.com/flanksource/telltale/sdk"
)

const (
	masked = "****"
	// minLine is the shortest line of a longer secret that is masked alone.
	minLine = 8
	// minPrinted is how many plain characters tell a secret from other text
	// when the rest of it may be printed in any form.
	minPrinted = 4
)

// newMask replaces the job's secret values, then what sdk.Mask recognizes. The
// values live in the returned function and nowhere else.
func newMask(values []string) func(string) string {
	secrets := slices.DeleteFunc(secretTexts(values), func(text string) bool { return strings.TrimSpace(text) == "" })
	slices.SortFunc(secrets, func(a, b string) int { return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b)) })
	pairs := []string{}
	var patterns []*regexp.Regexp
	for _, secret := range slices.Compact(secrets) {
		pairs = append(pairs, secret, masked)
		if pattern := printed(secret); pattern != nil {
			patterns = append(patterns, pattern)
		}
	}
	replacer := strings.NewReplacer(pairs...)
	return func(text string) string {
		text = replacer.Replace(text)
		for _, pattern := range patterns {
			text = pattern.ReplaceAllString(text, masked)
		}
		return sdk.Mask(text)
	}
}

// secretTexts are the values, and the longer lines of those of several lines.
func secretTexts(values []string) []string {
	var texts []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		texts = append(texts, value)
		if !strings.Contains(value, "\n") {
			continue
		}
		for line := range strings.Lines(value) {
			if line = strings.TrimSpace(line); len(line) >= minLine {
				texts = append(texts, line)
			}
		}
	}
	return texts
}

// printed matches secret as ps prints it, or is nil when it prints it as it
// is. Runs of spaces are read back as one, and a byte that is no printable
// ASCII is a ? or an escape of up to four characters, as the system has it.
func printed(secret string) *regexp.Regexp {
	var pattern strings.Builder
	plain, escaped, spaces := 0, 0, 0
	flush := func() {
		if escaped > 0 {
			fmt.Fprintf(&pattern, ".{1,%d}", min(1000, 4*escaped))
		} else if spaces > 0 {
			pattern.WriteString(`\s+`)
		}
		escaped, spaces = 0, 0
	}
	for i := range len(secret) {
		switch b := secret[i]; {
		case b == ' ':
			spaces++
		case b < ' ' || b > '~':
			escaped++
		default:
			flush()
			pattern.WriteString(regexp.QuoteMeta(string(b)))
			plain++
		}
	}
	flush()
	if plain == len(secret) || plain < minPrinted {
		return nil
	}
	return regexp.MustCompile("(?s)" + pattern.String())
}
