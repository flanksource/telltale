package egress

import (
	"fmt"
	"strings"
)

// specificity ranks how precisely candidate routes a request to target: a
// longer path prefix first, then an exact match entry over a glob, then a
// glob over an endpoint with no match. Zero means it does not route it.
func (r *route) specificity(target string) int {
	rank := -1
	if len(r.policy.Match) == 0 {
		rank = 0
	}
	for _, pattern := range r.policy.Match {
		if !r.family.targetMatch(pattern, target) {
			continue
		}
		if hasMeta(pattern) {
			rank = max(rank, 1)
		} else {
			rank = 2
		}
	}
	if rank < 0 {
		return 0
	}
	return (len(r.prefix)+1)*3 + rank
}

// overlapReason is why two endpoints could route one request at equal precedence,
// or "" when one always wins or they never meet.
func overlapReason(a, b *route) string {
	if a.scheme != b.scheme || a.hostport != b.hostport || a.prefix != b.prefix {
		return ""
	}
	if len(a.policy.Match) == 0 && len(b.policy.Match) == 0 {
		return "neither narrows it with match"
	}
	for _, x := range a.policy.Match {
		for _, y := range b.policy.Match {
			if a.family.caseless || b.family.caseless {
				x, y = strings.ToLower(x), strings.ToLower(y)
			}
			if hasMeta(x) == hasMeta(y) && mayOverlap(x, y) {
				return fmt.Sprintf("match %q and %q can both cover one target", x, y)
			}
		}
	}
	return ""
}

// mayOverlap reports whether two patterns of the same kind can match one
// target. It errs toward yes: a ** or two globs sharing a literal prefix in
// one segment are treated as overlapping.
func mayOverlap(x, y string) bool {
	xs, ys := strings.Split(strings.Trim(x, "/"), "/"), strings.Split(strings.Trim(y, "/"), "/")
	if strings.Contains(x, "**") || strings.Contains(y, "**") {
		return true
	}
	if len(xs) != len(ys) {
		return false
	}
	for i := range xs {
		if !segmentMayOverlap(xs[i], ys[i]) {
			return false
		}
	}
	return true
}

func segmentMayOverlap(x, y string) bool {
	switch {
	case !hasMeta(x) && !hasMeta(y):
		return x == y
	case !hasMeta(x):
		return globMatch(y, x)
	case !hasMeta(y):
		return globMatch(x, y)
	}
	px, py := literalPrefix(x), literalPrefix(y)
	return strings.HasPrefix(px, py) || strings.HasPrefix(py, px)
}

func hasMeta(pattern string) bool { return strings.ContainsAny(pattern, "*?[\\") }

func literalPrefix(pattern string) string {
	if i := strings.IndexAny(pattern, "*?[\\"); i >= 0 {
		return pattern[:i]
	}
	return pattern
}
