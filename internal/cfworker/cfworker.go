//go:build js && wasm

// Package cfworker is what telltale's Cloudflare Workers share. The runtime
// starts a program afresh for each request, so nothing in Go outlives one.
package cfworker

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"syscall/js"

	"github.com/syumai/workers-go"
	"github.com/syumai/workers-go/cloudflare"
	"github.com/syumai/workers-go/cloudflare/fetch"
)

// Serve answers one request with what build makes. /health answers 200 once
// that works and ready, if any, finds nothing missing.
func Serve(build func() (http.Handler, error), ready func() error) {
	workers.ServeNonBlock(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The library splits every header at its commas, even a date.
		for name, parts := range r.Header {
			r.Header.Set(name, strings.Join(parts, ","))
		}
		handler, err := build()
		if err == nil && r.URL.Path == "/health" {
			err = ready()
		}
		switch {
		case err != nil:
			fmt.Println("the gateway cannot start:", err)
			http.Error(w, "the gateway cannot start; see its log", http.StatusInternalServerError)
		case r.URL.Path == "/health":
			w.Header().Set("Content-Type", "application/json")
			said := struct {
				OK bool `json:"ok"`
				// Release tells whoever published the Worker which of its versions answers.
				Release string `json:"release,omitempty"`
			}{true, cloudflare.Getenv("RELEASE")}
			_ = json.NewEncoder(w).Encode(said)
		default:
			handler.ServeHTTP(w, r)
		}
	}))
	workers.Ready()
	select {}
}

// Settings are the Worker's variables, all of which must be set.
func Settings(names ...string) (map[string]string, error) {
	settings := map[string]string{}
	for _, name := range names {
		if settings[name] = cloudflare.Getenv(name); settings[name] == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	return settings, nil
}

// reference is how a secret in 1Password is written: op://vault/item/field.
const reference = "op://"

// Secret is what a binding holds: a Secrets Store secret, read each time so
// that a new one needs no deployment, or a secret of the Worker's own. What
// the binding holds, or name itself, may be a reference to 1Password.
func Secret(name string) (string, error) {
	if strings.HasPrefix(name, reference) {
		return onePassword(name)
	}
	binding := cloudflare.GetBinding(name)
	if binding.IsUndefined() {
		return "", fmt.Errorf("%s is not bound", name)
	}
	if binding.Type() == js.TypeString {
		return Value(binding.String())
	}
	value, err := Await(binding.Call("get"))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", name, err)
	}
	return Value(value.String())
}

// Value is raw, or what it refers to in 1Password.
func Value(raw string) (string, error) {
	if strings.HasPrefix(raw, reference) {
		return onePassword(raw)
	}
	return raw, nil
}

// onePassword asks the Worker bound as ONEPASSWORD, which keeps values for a
// while: gateway/src/onepassword.mjs.
func onePassword(reference string) (string, error) {
	binding := cloudflare.GetBinding("ONEPASSWORD")
	if binding.IsUndefined() {
		return "", fmt.Errorf("%s: ONEPASSWORD is not bound", reference)
	}
	value, err := Await(binding.Call("read", reference))
	if err != nil {
		return "", fmt.Errorf("%s: %w", reference, err)
	}
	if value.Type() != js.TypeString || value.String() == "" {
		return "", fmt.Errorf("%s is empty", reference)
	}
	return value.String(), nil
}

// Log prints entry as a line of JSON.
func Log[E any](entry E) {
	line, err := json.Marshal(entry)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(line))
}

// Outside reaches the internet, and follows no redirect.
type Outside struct{}

func (Outside) RoundTrip(r *http.Request) (*http.Response, error) {
	// Go gives a GET an empty body, and fetch throws at a GET with any.
	if r.Body == http.NoBody {
		r = r.Clone(r.Context())
		r.Body = nil
	}
	return fetch.NewClient().HTTPClient(fetch.RedirectModeManual).Transport.RoundTrip(r)
}

// Keys reads issuers' keys through Cloudflare's cache.
type Keys struct{}

func (Keys) RoundTrip(r *http.Request) (*http.Response, error) {
	cache := map[string]any{"cacheEverything": true, "cacheTtlByStatus": map[string]any{"200-299": 60, "300-599": 0}}
	// Not Global().Call: a Worker's fetch refuses the wrapper Go gets for globalThis.
	response, err := Await(js.Global().Get("fetch").Invoke(r.URL.String(), map[string]any{"cf": cache}))
	if err != nil {
		return nil, err
	}
	text, err := Await(response.Call("text"))
	if err != nil {
		return nil, err
	}
	status := response.Get("status").Int()
	return &http.Response{Status: http.StatusText(status), StatusCode: status, Body: io.NopCloser(strings.NewReader(text.String())), Request: r}, nil
}

// Await waits for a promise.
func Await(promise js.Value) (js.Value, error) {
	resolved, rejected := make(chan js.Value, 1), make(chan js.Value, 1)
	send := func(to chan js.Value) js.Func {
		return js.FuncOf(func(_ js.Value, args []js.Value) any { to <- args[0]; return nil })
	}
	then, failed := send(resolved), send(rejected)
	defer then.Release()
	defer failed.Release()
	promise.Call("then", then, failed)
	select {
	case value := <-resolved:
		return value, nil
	case reason := <-rejected:
		return js.Undefined(), errors.New(js.Global().Get("String").Invoke(reason).String())
	}
}
