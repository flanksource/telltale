package githubpin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Lookup is the ID of an owner or a repository.
type Lookup func(ctx context.Context, name string) (string, error)

// Change is an ID that a file lacks, or has another of.
type Change struct {
	Line int
	// Name is the owner or the repository, and Old is empty if there was no ID.
	Name, Old, New string
}

// Conflicts reports whether the name had the ID of something else.
func (c Change) Conflicts() bool { return c.Old != "" }

// edit replaces the bytes from start to end.
type edit struct {
	start, end int
	text       string
}

type pinner struct {
	ctx     context.Context
	lookup  Lookup
	text    []byte
	edits   []edit
	changes []Change
	errs    []error
}

var (
	number = regexp.MustCompile(`^[0-9]+$`)
	// quoted are the strings of TOML that settings are written in as JSON.
	quoted = regexp.MustCompile(`(?s)'''(.*?)'''|'([\[{][^'\n]*)'`)
)

// Pin adds the ID of each name in a file of YAML, JSON, Cedar or TOML, and says what it
// changed. The rest of the file stays as it is.
func Pin(ctx context.Context, lookup Lookup, file string, text []byte) ([]byte, []Change, error) {
	out, changes, err := pin(ctx, lookup, file, text)
	if err != nil || len(changes) == 0 {
		return text, nil, err
	}
	// The file is edited as text, so it is read again before anybody trusts it.
	if _, left, err := pin(ctx, lookup, file, out); err != nil || len(left) > 0 {
		return text, nil, fmt.Errorf("%s: the IDs cannot be added to a file written like this; add them by hand: %w", file, errors.Join(err, missing(changes)))
	}
	return out, changes, nil
}

func missing(changes []Change) error {
	errs := make([]error, len(changes))
	for i, c := range changes {
		errs[i] = fmt.Errorf("line %d: %s is %s", c.Line, c.Name, c.New)
	}
	return errors.Join(errs...)
}

func pin(ctx context.Context, lookup Lookup, file string, text []byte) ([]byte, []Change, error) {
	p := &pinner{ctx: ctx, lookup: lookup, text: text}
	switch filepath.Ext(file) {
	case ".cedar":
		p.cedar(0, len(text))
	case ".toml":
		for _, at := range quoted.FindAllSubmatchIndex(text, -1) {
			start, end := at[2], at[3]
			if start < 0 {
				start, end = at[4], at[5]
			}
			if trimmed := bytes.TrimSpace(text[start:end]); len(trimmed) > 0 && (trimmed[0] == '[' || trimmed[0] == '{') {
				p.yaml(start, end)
			}
		}
	default:
		p.yaml(0, len(text))
	}
	if len(p.errs) > 0 {
		return nil, nil, fmt.Errorf("%s: %w", file, errors.Join(p.errs...))
	}
	slices.SortStableFunc(p.edits, func(a, b edit) int { return b.start - a.start })
	out := slices.Clone(text)
	for _, e := range p.edits {
		out = slices.Replace(out, e.start, e.end, []byte(e.text)...)
	}
	return out, p.changes, nil
}

func (p *pinner) fail(at int, format string, args ...any) {
	p.errs = append(p.errs, fmt.Errorf("line %d: %w", p.line(at), fmt.Errorf(format, args...)))
}

func (p *pinner) line(at int) int { return 1 + bytes.Count(p.text[:at], []byte("\n")) }

// want looks up a name, and says whether the ID that is there has to change. A word
// such as REPLACE is no ID.
func (p *pinner) want(at int, name, there string) (id string, change bool) {
	id, err := p.lookup(p.ctx, name)
	if err != nil {
		p.fail(at, "%w", err)
		return "", false
	}
	if id == there {
		return id, false
	}
	if !number.MatchString(there) {
		there = ""
	}
	p.changes = append(p.changes, Change{Line: p.line(at), Name: name, Old: there, New: id})
	return id, true
}

// target is what a pattern for a repository can be held to: the repository, or its
// owner if it is for several.
func target(pattern string) (name, claim string, ok bool) {
	owner, repository, whole := strings.Cut(pattern, "/")
	if !whole || owner == "" || strings.ContainsAny(owner, `*?[\`) {
		return "", "", false
	}
	if repository == "" || strings.ContainsAny(repository, `*?[\`) {
		return owner, "repository_owner_id", true
	}
	return pattern, "repository_id", true
}
