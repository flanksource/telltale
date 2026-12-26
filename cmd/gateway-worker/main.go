//go:build js && wasm

// Command gateway-worker is pkg/proxy/gateway as a Cloudflare Worker. The
// runtime starts it afresh for each request.
package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"syscall/js"

	"github.com/syumai/workers-go/cloudflare"
	"github.com/syumai/workers-go/cloudflare/fetch"

	"github.com/flanksource/telltale/internal/cfworker"
	"github.com/flanksource/telltale/pkg/proxy/cedar"
	api "github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/gateway"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

const github = "https://token.actions.githubusercontent.com"

func main() {
	cfworker.Serve(build, ready)
}

func build() (http.Handler, error) {
	settings, err := cfworker.Settings("ACCOUNT_ID", "AUDIENCE", "OWNER_ID", "POLICY")
	if err != nil {
		return nil, err
	}
	policies, err := cedar.Load("policy.cedar", []byte(settings["POLICY"]))
	if err != nil {
		return nil, err
	}
	buckets, err := attachedBuckets()
	if err != nil {
		return nil, err
	}
	transform, err := transforms()
	if err != nil {
		return nil, err
	}
	transport := fetch.NewClient().HTTPClient(fetch.RedirectModeManual).Transport
	return gateway.New(gateway.Options{
		Account: settings["ACCOUNT_ID"], Worker: optional("WORKER"), Policies: policies, Token: token, Transport: transport, Buckets: buckets, Log: cfworker.Log[gateway.Entry],
		Transform: transform, Evaluate: cfworker.Transform,
		Verify: func(raw string) (*identity.Caller, error) {
			issuer, err := identity.New(identity.Config{
				Name: "github", Issuer: github, Audience: settings["AUDIENCE"], JWKS: github + "/.well-known/jwks",
				Require: map[string]string{"repository_owner_id": settings["OWNER_ID"]},
			}, cfworker.Keys{})
			if err != nil {
				return nil, err
			}
			return issuer.Verify(raw)
		},
	})
}

// ready reads the token, and has the transform compiled.
func ready() error {
	_, err := token()
	transform, invalid := transforms()
	return errors.Join(err, invalid, transform.Check(func(expression string, variables []string) error {
		return cfworker.CheckTransform(context.Background(), expression, variables)
	}))
}

// transforms is the optional variable TRANSFORM: an object with a request and
// a response expression, as text or as JSON.
func transforms() (*policy.HTTPTransform, error) {
	raw := cloudflare.GetBinding("TRANSFORM")
	if raw.IsUndefined() {
		return nil, nil
	}
	document := raw.String()
	if raw.Type() != js.TypeString {
		document = js.Global().Get("JSON").Call("stringify", raw).String()
	}
	var transform policy.HTTPTransform
	if err := json.Unmarshal([]byte(document), &transform, json.RejectUnknownMembers(true)); err != nil {
		return nil, errors.New("TRANSFORM is not an object with a request and a response expression")
	}
	return &transform, nil
}

func optional(name string) string {
	if value := cloudflare.GetBinding(name); value.Type() == js.TypeString {
		return value.String()
	}
	return ""
}

func token() (string, error) { return cfworker.Secret("CLOUDFLARE_TOKEN") }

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
		if stream, ok := file.(interface{ GetRawJSBody() js.Value }); ok {
			content = stream.GetRawJSBody()
		} else {
			// A transform read it, and gives none that is large.
			text, err := io.ReadAll(file)
			if err != nil {
				return api.NotSent{Err: fmt.Errorf("read the file: %w", err)}
			}
			content = js.Global().Get("Uint8Array").New(len(text))
			js.CopyBytesToJS(content, text)
		}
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
	_, err := cfworker.Await(b.Call("put", key, content, map[string]any{"httpMetadata": described}))
	return err
}
