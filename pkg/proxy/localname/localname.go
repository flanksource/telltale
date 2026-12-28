// Package localname keeps websites out of servers that only this computer reaches.
package localname

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Guard answers only to this computer's own names, for a server on a loopback address that
// doesn't ask who is calling. Any site can point a name of its own at 127.0.0.1, and its
// pages then have the server's origin, so the origin of a request says nothing without this.
type Guard struct {
	Next http.Handler
	// Allowed are names that it answers to as well.
	Allowed []string
	// Hint is what a refusal says that somebody can do.
	Hint string
}

func (g Guard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := normal(r.Host)
	if name != "localhost" && !strings.HasSuffix(name, ".localhost") && !net.ParseIP(name).IsLoopback() &&
		!slices.ContainsFunc(g.Allowed, func(allowed string) bool { return normal(allowed) == name }) {
		http.Error(w, fmt.Sprintf("this server answers only to localhost, not to %q%s", r.Host, g.Hint), http.StatusForbidden)
		return
	}
	g.Next.ServeHTTP(w, r)
}

// Validate refuses what is not the name of a host.
func Validate(name string) error {
	if normal(name) == "" || strings.ContainsAny(name, "/:*") {
		return fmt.Errorf("%q is not a host name such as telltale.example.com, without a scheme, port or pattern", name)
	}
	return nil
}

// normal is a host without its port, as names are compared.
func normal(host string) string {
	return strings.ToLower(strings.TrimSuffix((&url.URL{Host: host}).Hostname(), "."))
}
