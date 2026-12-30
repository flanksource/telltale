package accounts

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/flanksource/telltale/pkg/vault/hub/wire"
)

// document is the page's only HTML file. Its script shows what the path is for.
const document = "hub.html"

const (
	own = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'"
	// withClerk is what Clerk's own guide asks for, less inline scripts and those that are
	// built into the page. The others keep robots from signing up. Its forms can't do without
	// inline styles.
	withClerk = "default-src 'none'; script-src 'self' https://challenges.cloudflare.com https://*.protect.clerk.com; connect-src 'self' %s https://*.protect.clerk.com:*; " +
		"style-src 'self' 'unsafe-inline'; img-src 'self' data: https://img.clerk.com; font-src 'self'; worker-src 'self' blob:; " +
		"frame-src https://challenges.cloudflare.com https://*.protect.clerk.com; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
)

func (a *Accounts) pages(mux *http.ServeMux) {
	files := http.FileServerFS(a.options.Page)
	show := func(policy, referrer string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", policy)
			w.Header().Set("Referrer-Policy", referrer)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFileFS(w, r, a.options.Page, document)
		}
	}
	account := show(fmt.Sprintf(withClerk, a.options.Issuer), "strict-origin")
	mux.HandleFunc("GET /{$}", account)
	mux.HandleFunc("GET /sign-in", account)
	// Its address has a code after the #, so the page there can reach nobody.
	mux.HandleFunc("GET "+wire.Start, show(own, "no-referrer"))
	mux.HandleFunc("GET /assets/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		files.ServeHTTP(w, r)
	})
}
