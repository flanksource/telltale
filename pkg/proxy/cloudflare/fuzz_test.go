package cloudflare_test

import (
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http/httptest"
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

// An upload that is passed on whole must read back as what was judged, however it was written.
func FuzzReadUpload(f *testing.F) {
	part := func(name, rest, text string) string {
		return "--b\r\nContent-Disposition: form-data; name=\"" + name + "\"" + rest + "\r\n\r\n" + text + "\r\n"
	}
	f.Add(part("metadata", "", `{"bindings":[]}`) + part("a.js", `; filename="a.js"`, "x") + "--b--\r\n")
	f.Add(part("metadata", "", `{"bindings":[]}`) + part("metadata", `; filename="m"`, `{"bindings":[{"type":"d1","name":"A","id":"x"}]}`) + "--b--\r\n")
	f.Add(part("metadata", "", `{"bindings":[]}`) + part("a", `; name="metadata"; filename="a"`, "{}") + "--b--\r\n")
	f.Add(part("metadata", "", `{"bindings":[]}`) + part("a", `; filename="a"`, "\r\n--b--\r\n--b\r\nContent-Disposition: form-data; name=\"metadata\"\r\n\r\n{}") + "--b--\r\n")
	f.Fuzz(func(t *testing.T, body string) {
		r := httptest.NewRequest("POST", "https://api.cloudflare.com"+accounts+"/workers/scripts/app/versions", strings.NewReader(body))
		r.Header.Set("Content-Type", "multipart/form-data; boundary=b")
		access, out, err := cloudflare.Read(account, r)
		if err != nil {
			return
		}
		sent, err := io.ReadAll(out.Body)
		if err != nil {
			return
		}
		_, params, _ := mime.ParseMediaType(out.Header.Get("Content-Type"))
		if n := strings.Count(string(sent), `name="metadata"`); n < 1 {
			t.Fatalf("sent %q without its metadata", sent)
		}
		form, err := multipart.NewReader(strings.NewReader(string(sent)), params["boundary"]).ReadForm(1 << 20)
		if err != nil {
			t.Fatalf("sent %q, which does not read back: %v", sent, err)
		}
		if len(form.Value) != 1 || len(form.Value["metadata"]) != 1 || form.File["metadata"] != nil {
			t.Fatalf("sent %q, whose metadata is not one value", sent)
		}
		var metadata any
		if err := json.Unmarshal([]byte(form.Value["metadata"][0]), &metadata); err != nil {
			t.Fatal(err)
		}
		again, err := cloudflare.Decode(account, cloudflare.Request{Method: "POST", Target: accounts + "/workers/scripts/app/versions", Body: metadata})
		if err != nil || !slices.Equal(again.Attachments, access.Attachments) {
			t.Fatalf("judged %v, but sent %v, %v", access.Attachments, again.Attachments, err)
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
	f.Add(`{"name":"A","type":"ratelimit","namespace_id":"SECRET"}`)
	f.Add(`{"name":"A","type":"kv_namespace","namespace_id":"SECRET"}`)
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
		for _, name := range []string{"id", "bucket_name", "service", "script_name", "namespace_id", "jurisdiction", "entrypoint", "environment"} {
			id, named := fields[name].(string)
			if named && !slices.ContainsFunc(access.Attachments, func(a string) bool { return strings.Contains(a, id) }) {
				t.Fatalf("%s names %q, but only %v is attached", binding, id, access.Attachments)
			}
		}
	})
}
