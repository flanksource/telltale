package cloudflare_test

import (
	"encoding/json"
	"net/url"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
)

// Whatever Decode accepts must mean the same to any other reader of the URL.
func FuzzDecodeTarget(f *testing.F) {
	for _, seed := range []string{
		accounts + "/r2/buckets/files/objects/releases/a", accounts + "/r2/buckets/files/objects/releases/../a",
		accounts + "/r2/buckets/files/objects/%2e%2e/a", accounts + "/r2/buckets/files/objects/a?x=1", accounts + "//r2/buckets/files/objects/a#b",
		accounts + "/r2/buckets/files/objects/!0",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, target string) {
		access, err := cloudflare.Decode(account, cloudflare.Request{Method: "PUT", Target: target})
		if err != nil {
			return
		}
		parsed, err := url.Parse("https://api.cloudflare.com" + target)
		if err != nil || parsed.Host != "api.cloudflare.com" || parsed.Fragment != "" {
			t.Fatalf("accepted %q, which parses as %v, %v", target, parsed, err)
		}
		if parsed.Path != path.Clean(parsed.Path) || parsed.RawPath != "" {
			t.Fatalf("accepted %q, whose path is not canonical", target)
		}
		if want := accounts + "/r2/buckets/" + access.Resource.ID + "/objects/" + access.Key; parsed.Path != want {
			t.Fatalf("read %q as %q", target, want)
		}
	})
}

// Every resource id a version names must show up in its attachments, wherever it hides.
func FuzzDecodeBindings(f *testing.F) {
	f.Add(`{"name":"A","type":"d1","id":"SECRET"}`)
	f.Add(`{"name":"A","type":"d1","id":"x","ID":"SECRET"}`)
	f.Add(`{"name":"A","type":"r2_bucket","bucket_name":"SECRET"}`)
	f.Add(`{"name":"A","type":"service","service":"SECRET","entrypoint":"x"}`)
	f.Add(`{"name":"A","type":"durable_object_namespace","class_name":"B","script_name":"SECRET"}`)
	f.Fuzz(func(t *testing.T, binding string) {
		var fields map[string]any
		if json.Unmarshal([]byte(binding), &fields) != nil {
			return
		}
		access, err := cloudflare.Decode(account, cloudflare.Request{
			Method: "POST", Target: accounts + "/workers/scripts/app/versions",
			Body: map[string]any{"bindings": []any{fields}},
		})
		if err != nil {
			return
		}
		for _, name := range []string{"id", "bucket_name", "service", "script_name"} {
			id, named := fields[name].(string)
			if named && !slices.ContainsFunc(access.Attachments, func(a string) bool { return strings.HasSuffix(a, ":"+id) }) {
				t.Fatalf("%s names %q, but only %v is attached", binding, id, access.Attachments)
			}
		}
	})
}
