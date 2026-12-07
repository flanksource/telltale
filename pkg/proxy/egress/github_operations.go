package egress

import (
	"path"
	"slices"
	"strings"
)

//go:generate go run ../../../hack/githubops

// githubOperation names one GitHub REST route by the operationId GitHub's
// OpenAPI description gives it. githubOperations, in
// github_operations_gen.go, is written by `task generate`. A request whose
// route is in no entry is still read or write, so a rule that names only
// operations permits nothing else.
type githubOperation struct {
	method, path, id string
}

type githubRoute struct {
	segments []string
	literals int
	id       string
}

// githubRoutes are the operations by method, their templates split and
// lowercased once, as request segments are.
var githubRoutes = func() map[string][]githubRoute {
	routes := map[string][]githubRoute{}
	for _, op := range githubOperations {
		segments := strings.Split(strings.ToLower(strings.TrimPrefix(op.path, "/")), "/")
		literals := 0
		for _, segment := range segments {
			if !strings.HasPrefix(segment, "{") {
				literals++
			}
		}
		routes[op.method] = append(routes[op.method], githubRoute{segments, literals, op.id})
	}
	return routes
}()

// githubOperationIDs are the operation names a github rule may use.
func githubOperationIDs() []string {
	var ids []string
	for _, op := range githubOperations {
		ids = append(ids, op.id)
	}
	return ids
}

// githubOperationID is the operation a request's lowercased path segments
// route to, or "" when no template matches. A literal segment beats a
// parameter, so /pulls/comments is never read as pull number "comments".
func githubOperationID(method string, segments []string) string {
	best, bestLiterals := "", -1
	for _, route := range githubRoutes[method] {
		if len(route.segments) != len(segments) || route.literals <= bestLiterals {
			continue
		}
		matched := true
		for i, part := range route.segments {
			if !strings.HasPrefix(part, "{") && part != segments[i] {
				matched = false
				break
			}
		}
		if matched {
			best, bestLiterals = route.id, route.literals
		}
	}
	return best
}

// operationMatch reports whether a rule's verb glob names operation.
func operationMatch(pattern, operation string) bool {
	ok, err := path.Match(pattern, operation)
	return err == nil && ok
}

// namesOperation reports whether pattern matches at least one operation.
func (f *family) namesOperation(pattern string) bool {
	return slices.ContainsFunc(f.operations, func(id string) bool { return operationMatch(pattern, id) })
}
