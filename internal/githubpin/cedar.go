package githubpin

import (
	"bytes"
	"regexp"
	"strings"
)

var (
	cedarName = regexp.MustCompile(`(?:context\.(repository|repository_owner)|principal\.getTag\("(repository|repository_owner)"\)) == "([^"\n]+)"`)
	cedarSkip = regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"|//[^\n]*`)
	effect    = regexp.MustCompile(`\b(permit|forbid)\s*\(`)
	condition = regexp.MustCompile(`\b(when|unless)\s*\{`)
	negation  = regexp.MustCompile(`!(?:[^=]|$)`)
)

// cedar pins the names that conditions compare with ==. Only where a match gives
// access is an ID more to match: elsewhere it would let somebody through.
func (p *pinner) cedar(start, end int) {
	text := p.text[start:end]
	// The same length, so that places in it are places in the text.
	code := cedarSkip.ReplaceAllFunc(text, func(skipped []byte) []byte {
		if skipped[0] == '/' {
			return bytes.Repeat([]byte(" "), len(skipped))
		}
		return []byte(`"` + strings.Repeat("_", len(skipped)-2) + `"`)
	})
	for _, at := range cedarName.FindAllSubmatchIndex(text, -1) {
		if bytes.HasPrefix(code[at[0]:], []byte(" ")) {
			continue // in a comment
		}
		claim, tag := group(text, at, 1), false
		if claim == "" {
			claim, tag = group(text, at, 2), true
		}
		name := group(text, at, 3)
		// A repository without an owner is not GitHub's claim, but a value of the request.
		if claim == "repository" && !strings.Contains(name, "/") {
			continue
		}
		effects, conditions := effect.FindAllSubmatchIndex(code[:at[0]], -1), condition.FindAllSubmatchIndex(code[:at[0]], -1)
		if len(effects) == 0 || len(conditions) == 0 {
			p.fail(start+at[0], "%s is outside of a condition", name)
			continue
		}
		open := conditions[len(conditions)-1]
		gives := (group(code, effects[len(effects)-1], 1) == "permit") == (group(code, open, 1) == "when")
		if !gives || negation.Match(code[open[1]:at[0]]) {
			p.fail(start+at[0], "%s is where a match takes access away: use its ID there, and not its name", name)
			continue
		}
		p.compare(start, at, claim, name, tag, open[1], code)
	}
}

func group(text []byte, at []int, n int) string {
	if at[2*n] < 0 {
		return ""
	}
	return string(text[at[2*n]:at[2*n+1]])
}

// compare holds a comparison with a name to its ID too, in the same condition.
func (p *pinner) compare(start int, at []int, claim, name string, tag bool, open int, code []byte) {
	text := p.text[start : start+len(code)]
	left := "context." + claim + "_id"
	if tag {
		left = `principal.getTag("` + claim + `_id")`
	}
	there := regexp.MustCompile(regexp.QuoteMeta(left) + ` == "([^"\n]*)"`)
	closed := len(code)
	if i := bytes.IndexByte(code[at[1]:], ';'); i >= 0 {
		closed = at[1] + i
	}
	// With several names in a condition, only the ID right after a name is its own.
	from, to := open, closed
	if len(cedarName.FindAll(text[open:closed], -1)) > 1 {
		from, to = at[1], at[1]
		if next := regexp.MustCompile(`^\s*&&\s*(?:principal\.hasTag\("[a-z_]+"\)\s*&&\s*)?` + there.String()).FindIndex(text[at[1]:closed]); next != nil {
			to = at[1] + next[1]
		}
	}
	found := there.FindSubmatchIndex(text[from:to])
	old := ""
	if found != nil {
		old = string(text[from+found[2] : from+found[3]])
	}
	id, change := p.want(start+at[0], name, old)
	if !change {
		return
	}
	if found != nil {
		p.edits = append(p.edits, edit{start + from + found[2], start + from + found[3], id})
		return
	}
	if tag {
		left = `principal.hasTag("` + claim + `_id") && ` + left
	}
	p.edits = append(p.edits, edit{start + at[1], start + at[1], ` && ` + left + ` == "` + id + `"`})
}
