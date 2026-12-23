//go:build js && wasm

// Command gateway-worker is pkg/proxy/gateway as a Cloudflare Worker. The
// runtime starts it afresh for each request.
package main

import (
	"context"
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

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	api "github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/gateway"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

const github = "https://token.actions.githubusercontent.com"

func main() {
	workers.ServeNonBlock(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The library splits every header at its commas, even a date.
		for name, parts := range r.Header {
			r.Header.Set(name, strings.Join(parts, ","))
		}
		serve(w, r)
	}))
	workers.Ready()
	select {}
}

func serve(w http.ResponseWriter, r *http.Request) {
	handler, err := build()
	if err == nil && r.URL.Path == "/health" {
		_, err = token()
	}
	switch {
	case err != nil:
		fmt.Println("the gateway cannot start:", err)
		http.Error(w, "the gateway cannot start; see its log", http.StatusInternalServerError)
	case r.URL.Path == "/health":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	default:
		handler.ServeHTTP(w, r)
	}
}

func build() (http.Handler, error) {
	settings := map[string]string{}
	for _, name := range []string{"ACCOUNT_ID", "AUDIENCE", "OWNER_ID", "POLICY"} {
		if settings[name] = cloudflare.Getenv(name); settings[name] == "" {
			return nil, fmt.Errorf("%s is not set", name)
		}
	}
	policies, err := cedar.Load("policy.cedar", []byte(settings["POLICY"]))
	if err != nil {
		return nil, err
	}
	buckets, err := attachedBuckets()
	if err != nil {
		return nil, err
	}
	transport := fetch.NewClient().HTTPClient(fetch.RedirectModeManual).Transport
	return gateway.New(gateway.Options{
		Account: settings["ACCOUNT_ID"], Policies: policies, Token: token, Transport: transport, Buckets: buckets, Log: log,
		Verify: func(raw string) (*identity.Caller, error) {
			issuer, err := identity.New(identity.Config{
				Issuer: github, Audience: settings["AUDIENCE"], JWKS: github + "/.well-known/jwks",
				Require: map[string]string{"repository_owner_id": settings["OWNER_ID"]},
			}, githubKeys{})
			if err != nil {
				return nil, err
			}
			return issuer.Verify(raw)
		},
	})
}

// githubKeys reads GitHub's keys through Cloudflare's cache, since nothing in
// Go outlives a request.
type githubKeys struct{}

func (githubKeys) RoundTrip(r *http.Request) (*http.Response, error) {
	cache := map[string]any{"cacheEverything": true, "cacheTtlByStatus": map[string]any{"200-299": 60, "300-599": 0}}
	// Not Global().Call: a Worker's fetch refuses the wrapper Go gets for globalThis.
	response, err := await(js.Global().Get("fetch").Invoke(r.URL.String(), map[string]any{"cf": cache}))
	if err != nil {
		return nil, err
	}
	text, err := await(response.Call("text"))
	if err != nil {
		return nil, err
	}
	status := response.Get("status").Int()
	return &http.Response{Status: http.StatusText(status), StatusCode: status, Body: io.NopCloser(strings.NewReader(text.String())), Request: r}, nil
}

func log(entry gateway.Entry) {
	line, err := json.Marshal(entry)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(line))
}

// token is read from Secrets Store each time, so a new one needs no deployment.
func token() (string, error) {
	secret := cloudflare.GetBinding("CLOUDFLARE_TOKEN")
	if secret.IsUndefined() {
		return "", errors.New("CLOUDFLARE_TOKEN is not bound")
	}
	value, err := await(secret.Call("get"))
	if err != nil {
		return "", fmt.Errorf("read CLOUDFLARE_TOKEN: %w", err)
	}
	return value.String(), nil
}

// attachedBuckets are the bindings BUCKETS names, by bucket.
func attachedBuckets() (map[string]api.Bucket, error) {
	names := cloudflare.GetBinding("BUCKETS")
	if names.IsUndefined() {
		return nil, nil
	}
	buckets := map[string]api.Bucket{}
	keys := js.Global().Get("Object").Call("keys", names)
	for i := range keys.Length() {
		name := keys.Index(i).String()
		binding := cloudflare.GetBinding(names.Get(name).String())
		if binding.IsUndefined() {
			return nil, fmt.Errorf("BUCKETS names the binding %s, which does not exist", names.Get(name))
		}
		buckets[name] = bucket{binding}
	}
	return buckets, nil
}

type bucket struct{ js.Value }

// metadata is what R2 calls each header a file is stored with.
var metadata = map[string]string{
	"Content-Type": "contentType", "Content-Encoding": "contentEncoding", "Content-Language": "contentLanguage",
	"Content-Disposition": "contentDisposition", "Cache-Control": "cacheControl",
}

// Put hands R2 the request's own stream, so a file never enters Go's memory.
func (b bucket) Put(_ context.Context, key string, file io.Reader, size int64, header http.Header) error {
	content := js.ValueOf("")
	if size > 0 {
		stream, ok := file.(interface{ GetRawJSBody() js.Value })
		if !ok {
			return api.NotSent{Err: fmt.Errorf("a %T is not the request's own stream", file)}
		}
		content = stream.GetRawJSBody()
	}
	described := map[string]any{}
	for name, field := range metadata {
		if value := header.Get(name); value != "" {
			described[field] = value
		}
	}
	if value := header.Get("Expires"); value != "" {
		at, err := http.ParseTime(value)
		if err != nil {
			return api.NotSent{Err: fmt.Errorf("expires: %w", err)}
		}
		described["cacheExpiry"] = js.Global().Get("Date").New(at.UnixMilli())
	}
	_, err := await(b.Call("put", key, content, map[string]any{"httpMetadata": described}))
	return err
}

func await(promise js.Value) (js.Value, error) {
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
