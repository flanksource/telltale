package endpoint

import "net/http"

// The groups of Cedar actions that cut across targets. Each action of a request
// is in one, so that one rule can be for GitHub, Cloudflare and all others.
const (
	Read   = "read"
	Write  = "write"
	Delete = "delete"
	Call   = "call"
)

// Groups are all of them.
var Groups = []string{Read, Write, Delete, Call}

// MethodGroup is the group of a request that is known by its method alone.
func MethodGroup(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return Read
	case http.MethodDelete:
		return Delete
	}
	return Write
}
