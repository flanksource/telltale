// Package accesssetup makes what an access broker needs from others: GitHub Apps
// whose keys only a key service has, and the clients that people sign in with. A
// person confirms each in their own browser.
package accesssetup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/github"

	"github.com/flanksource/telltale/internal/calls"
)

// GitHub is where Apps are made.
type GitHub struct {
	// Web and API are https://github.com and https://api.github.com, but for tests.
	Web, API string
	// Transport must keep nothing.
	Transport http.RoundTripper
	// Browse opens a page for the person.
	Browse func(page string) error
	// Tell says what they have to do.
	Tell func(format string, args ...any)
	// Poll is how often GitHub is asked whether they did.
	Poll time.Duration
	// Calls says what is called.
	Calls *calls.Announcer
}

// ask says a call, and makes it. as is who GitHub sees.
func (g GitHub) ask(ctx context.Context, as string, call credential.Call, into any) error {
	address := call.URL
	for _, secret := range call.Secrets {
		address = strings.ReplaceAll(address, url.PathEscape(secret), "<one-time code>")
	}
	g.Calls.Asked("GitHub "+call.Method+" "+address, calls.Option{Name: "as", Value: as}, calls.Option{Name: "body", Value: call.JSON})
	return credential.Ask(ctx, g.Transport, call, into)
}

var headers = map[string]string{"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28", "User-Agent": "telltale"}

// Who GitHub sees in a call.
const (
	asApp          = "the App, by a token that its key in Cloud KMS signs"
	asInstallation = "the App's installation, by a token that only reads metadata"
)

// App is a GitHub App to make in an organization.
type App struct {
	Organization string
	Name         string
	// Homepage is what the App says it is for.
	Homepage    string
	Permissions map[string]string
	// Callbacks are where people come back to who sign in with it.
	Callbacks []string
}

// Made is a new App, with secrets that GitHub shows once.
type Made struct {
	ID           int64  `json:"id"`
	Slug         string `json:"slug"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	PEM          string `json:"pem"`
}

// Manifest is what GitHub makes the App from.
func (a App) Manifest(redirect string) ([]byte, error) {
	manifest := map[string]any{
		"name": a.Name, "url": a.Homepage, "redirect_url": redirect, "public": false,
		// GitHub wants an address also where no events are sent.
		"hook_attributes": map[string]any{"url": a.Homepage, "active": false},
	}
	if len(a.Permissions) > 0 {
		manifest["default_permissions"] = a.Permissions
	}
	if len(a.Callbacks) > 0 {
		manifest["callback_urls"] = a.Callbacks
	}
	return json.Marshal(manifest)
}

var form = template.Must(template.New("form").Parse(`<!doctype html><meta charset="utf-8"><title>Telltale</title>
<form method="post" action="{{.Action}}"><input type="hidden" name="manifest" value="{{.Manifest}}"><button>Continue to GitHub</button></form>
<script>document.forms[0].submit()</script>`))

// Create has the person confirm a new App on GitHub, whose page sends them back with
// a code that is good for one exchange.
func (g GitHub) Create(ctx context.Context, app App) (*Made, error) {
	if app.Organization == "" || app.Name == "" || app.Homepage == "" {
		return nil, errors.New("a GitHub App needs an organization, a name and a homepage")
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	address, state := "http://"+listener.Addr().String(), rand.Text()
	manifest, err := app.Manifest(address + "/callback")
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	codes := make(chan string, 1)
	action := g.Web + "/organizations/" + url.PathEscape(app.Organization) + "/settings/apps/new?state=" + state
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: pages(action, string(manifest), state, codes)}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Close() }()

	g.Calls.Made("GitHub POST "+g.Web+"/organizations/"+url.PathEscape(app.Organization)+"/settings/apps/new, by your browser", calls.Option{Name: "manifest", Value: json.RawMessage(manifest)})
	g.Tell("Confirm the GitHub App %q in your browser. If none opens, go to:\n\n%s/\n\nIf GitHub says that the manifest is not valid, stop this with Ctrl+C. \"Default permission records resource\" is about the name of a permission.\n", app.Name, address)
	if err := g.Browse(address + "/"); err != nil {
		g.Tell("Your browser could not be opened: %v", err)
	}
	var code string
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for GitHub: %w", context.Cause(ctx))
	case code = <-codes:
	}
	var made Made
	if err := g.ask(ctx, "nobody: the code is enough", credential.Call{Method: http.MethodPost, URL: g.API + "/app-manifests/" + url.PathEscape(code) + "/conversions", Header: headers, Secrets: []string{code}}, &made); err != nil {
		return nil, fmt.Errorf("take over the new GitHub App: %w", err)
	}
	if made.ID == 0 || made.Slug == "" || made.ClientID == "" || made.ClientSecret == "" || made.PEM == "" {
		return nil, errors.New("the answer of GitHub lacks a part of the new App")
	}
	return &made, nil
}

// pages sends the browser to GitHub, and takes it back with the code. Any page can
// call this, so only a request with the state counts, and only the first.
func pages(action, manifest, state string, codes chan<- string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = form.Execute(w, map[string]string{"Action": action, "Manifest": manifest})
	})
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		query := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 || query.Get("code") == "" {
			http.Error(w, "This is not the answer that telltale is waiting for.", http.StatusBadRequest)
			return
		}
		select {
		case codes <- query.Get("code"):
		default:
		}
		_, _ = fmt.Fprintln(w, "Go back to your terminal. You can close this page.")
	})
	return mux
}

type installation struct {
	ID        int64  `json:"id"`
	Selection string `json:"repository_selection"`
	Account   struct {
		Login string `json:"login"`
	} `json:"account"`
}

// Install has the person install an App, until it covers repositories and no others.
// It gives the installation's ID. Asking GitHub shows that sign has the App's key.
func (g GitHub) Install(ctx context.Context, app github.Installed, slug, organization string, repositories []string, sign github.Sign) (int64, error) {
	prove := func() (string, error) { return github.Assertion(ctx, app, sign, time.Now()) }
	page := g.Web + "/apps/" + url.PathEscape(slug) + "/installations/new"
	said := ""
	for first := true; ; first = false {
		found, wrong, err := g.installed(ctx, prove, organization, repositories)
		switch {
		case err != nil:
			return 0, err
		case found != 0 && wrong == "":
			return found, nil
		case first:
			g.Tell("Install the App on only %s of %s. If no browser opens, go to:\n\n%s\n", strings.Join(repositories, ", "), organization, page)
			if err := g.Browse(page); err != nil {
				g.Tell("Your browser could not be opened: %v", err)
			}
		case wrong != "" && wrong != said:
			g.Tell("%s. Change that in the App's settings: %s", wrong, page)
			said = wrong
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("wait for the installation: %w", context.Cause(ctx))
		case <-time.After(g.Poll):
		}
	}
}

// installed is the installation in an organization, and what is wrong with it.
func (g GitHub) installed(ctx context.Context, prove func() (string, error), organization string, repositories []string) (int64, string, error) {
	proof, err := prove()
	if err != nil {
		return 0, "", fmt.Errorf("sign as the GitHub App: %w", err)
	}
	var all []installation
	if err := g.ask(ctx, asApp, credential.Call{Method: http.MethodGet, URL: g.API + "/app/installations", Bearer: proof, Header: headers}, &all); err != nil {
		return 0, "", fmt.Errorf("ask GitHub where the App is installed: %w", err)
	}
	i := slices.IndexFunc(all, func(one installation) bool { return strings.EqualFold(one.Account.Login, organization) })
	if i < 0 {
		return 0, "", nil
	}
	if all[i].Selection != "selected" {
		return all[i].ID, "The App is on every repository", nil
	}
	covered, err := g.covered(ctx, proof, all[i].ID)
	if err != nil {
		return 0, "", err
	}
	want := slices.Sorted(slices.Values(repositories))
	if !slices.Equal(covered, want) {
		return all[i].ID, fmt.Sprintf("The App is on %s, and should be on %s", strings.Join(covered, ", "), strings.Join(want, ", ")), nil
	}
	return all[i].ID, "", nil
}

// covered are the names of the repositories that an installation has.
func (g GitHub) covered(ctx context.Context, proof string, id int64) (names []string, err error) {
	var token struct {
		Token string `json:"token"`
	}
	if err := g.ask(ctx, asApp, credential.Call{Method: http.MethodPost, URL: g.API + "/app/installations/" + strconv.FormatInt(id, 10) + "/access_tokens", Bearer: proof, Header: headers,
		JSON: map[string]any{"permissions": map[string]string{"metadata": "read"}}}, &token); err != nil {
		return nil, fmt.Errorf("ask GitHub for a token of the App: %w", err)
	}
	defer func() {
		err = errors.Join(err, g.ask(ctx, asInstallation, credential.Call{Method: http.MethodDelete, URL: g.API + "/installation/token", Bearer: token.Token, Header: headers}, nil))
	}()
	var list struct {
		Total        int `json:"total_count"`
		Repositories []struct {
			Name string `json:"name"`
		} `json:"repositories"`
	}
	if err := g.ask(ctx, asInstallation, credential.Call{Method: http.MethodGet, URL: g.API + "/installation/repositories?per_page=100", Bearer: token.Token, Header: headers}, &list); err != nil {
		return nil, fmt.Errorf("ask GitHub for the repositories of the App: %w", err)
	}
	for _, one := range list.Repositories {
		names = append(names, one.Name)
	}
	if list.Total > len(names) {
		names = append(names, fmt.Sprintf("%d more", list.Total-len(names)))
	}
	slices.Sort(names)
	return names, nil
}
