package signin

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/flanksource/telltale/pkg/proxy/oauth"
)

const style = `body{font:16px/1.5 system-ui,sans-serif;max-width:30rem;margin:12vh auto;padding:0 1.25rem;color:#1b1f24;background:#fff}
h1{font-size:1.35rem;line-height:1.3}dt{color:#57606a;font-size:.85rem;margin-top:.75rem}dd{margin:0;overflow-wrap:anywhere}
button{font:inherit;padding:.6rem 1.1rem;border-radius:.4rem;border:1px solid #8c959f;background:none;color:inherit;cursor:pointer;margin:1.5rem .5rem 0 0}
button[value=continue]{background:#1f5fbf;border-color:#1f5fbf;color:#fff}
@media(prefers-color-scheme:dark){body{color:#e6edf3;background:#0d1117}dt{color:#9198a1}}`

var pages = template.Must(template.New("ask").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>{{if .Name}}Sign in{{else}}Sign-in stopped{{end}}</title><style>` + style + `</style></head>
<body><main>{{if .Name}}<h1>Let {{.Name}} use {{.Server}} as you?</h1>
<p>It will be able to {{.Purpose}}, for up to {{.Lifetime}}. Go on only if you just asked for this.</p>
<dl><dt>The app says it is</dt><dd>{{.Name}}</dd><dt>Its address</dt><dd>{{.Client}}</dd><dt>You will go back to</dt><dd>{{.Redirect}}</dd></dl>
<form method="post" action="/approve"><input type="hidden" name="request" value="{{.Request}}">
<button name="answer" value="continue">Continue with {{.Provider}}</button><button name="answer" value="cancel">Cancel</button></form>
{{else}}<h1>Sign-in stopped</h1><p>{{.Problem}}</p>{{end}}</main></body></html>
`))

type page struct {
	Name, Server, Client, Redirect, Request, Provider, Purpose, Lifetime, Problem string
}

// ask shows what a person is about to allow. The client chose its name, so the
// page also has what it could not make up.
func (s *Server) ask(w http.ResponseWriter, client oauth.Client, in signIn, request string) {
	to := in.redirect
	if u, err := url.Parse(in.redirect); err == nil {
		if to = u.Host; u.Scheme == "http" {
			to = "an app on this computer (" + u.Host + ")"
		}
	}
	name := client.Name
	if name == "" {
		name = "an app without a name"
	}
	show(w, http.StatusOK, page{
		Name: name, Server: in.server, Client: in.client, Redirect: to, Request: request, Provider: title(s.Provider.Name),
		Purpose: s.Purpose, Lifetime: inWords(s.Lifetime),
	})
}

// stop shows why a sign-in does not go on.
func (s *Server) stop(w http.ResponseWriter, status int, problem string) {
	show(w, status, page{Problem: problem})
}

// fail is stop for what is not the person's to know.
func (s *Server) fail(w http.ResponseWriter, what string, err error) {
	s.Log(Entry{Event: "sign-in", Reason: "cannot " + what + ": " + err.Error()})
	s.stop(w, http.StatusBadGateway, "The gateway could not go on with your sign-in. Try again in a moment.")
}

// show writes a page that no other can frame, and that runs nothing. It sets no
// form-action, which browsers also hold to wherever the provider redirects.
func show(w http.ResponseWriter, status int, p page) {
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Frame-Options", "DENY")
	w.WriteHeader(status)
	_ = pages.Execute(w, p)
}

// inWords is a number of whole hours, in days where it is two or more.
func inWords(lifetime time.Duration) string {
	hours := int(lifetime / time.Hour)
	switch {
	case hours == 1:
		return "1 hour"
	case hours >= 48 && hours%24 == 0:
		return fmt.Sprintf("%d days", hours/24)
	}
	return fmt.Sprintf("%d hours", hours)
}

func title(name string) string {
	if name == "" {
		return name
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// printable is text from outside for a sentence of ours.
func printable(value string) string {
	value = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, value)
	if runes := []rune(value); len(runes) > 100 {
		value = string(runes[:100])
	}
	return value
}
