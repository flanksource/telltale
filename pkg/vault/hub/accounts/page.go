package accounts

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"

	"github.com/flanksource/telltale/pkg/vault/hub/wire"
)

// document is the page's only HTML file. Its script shows what the path is for.
const document = "hub.html"

const (
	own = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'"
	// ofApp also asks the hub which app there is.
	ofApp = "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'"
	// withClerk is what Clerk's own guide asks for, less inline scripts and those that are
	// built into the page. The others keep robots from signing up. Its forms can't do without
	// inline styles.
	withClerk = "default-src 'none'; script-src 'self' https://challenges.cloudflare.com https://*.protect.clerk.com; connect-src 'self' %s https://*.protect.clerk.com:*; " +
		"style-src 'self' 'unsafe-inline'; img-src 'self' data: https://img.clerk.com; font-src 'self'; worker-src 'self' blob:; " +
		"frame-src https://challenges.cloudflare.com https://*.protect.clerk.com; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
)

// manifest is what iOS reads to install an app that is not from the App Store.
const manifest = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>items</key><array><dict>
<key>assets</key><array><dict><key>kind</key><string>software-package</string><key>url</key><string>%s</string></dict></array>
<key>metadata</key><dict><key>bundle-identifier</key><string>com.flanksource.telltale.vault</string><key>bundle-version</key><string>%s</string><key>kind</key><string>software</string><key>title</key><string>Telltale vault</string></dict>
</dict></array></dict></plist>
`

func (a *App) install(w http.ResponseWriter, _ *http.Request) {
	escaped := func(text string) string {
		var out bytes.Buffer
		xml.Escape(&out, []byte(text))
		return out.String()
	}
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = fmt.Fprintf(w, manifest, escaped(a.URL), escaped(a.Version))
}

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
	mux.HandleFunc("GET "+wire.App, show(ofApp, "no-referrer"))
	if a.options.App != nil && a.options.App.URL != "" {
		mux.HandleFunc("GET "+wire.App+"/manifest.plist", a.options.App.install)
	}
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
