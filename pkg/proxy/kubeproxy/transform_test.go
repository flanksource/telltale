package kubeproxy

import (
	"context"
	"encoding/json/jsontext"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/flanksource/telltale/pkg/proxy/intercept"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func evaluate(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
	return transform.Evaluate(expression, variables)
}

// A transform changes what passes, and never sees the cluster's credential.
func TestTransformsWhatPassesWithoutTheClustersCredential(t *testing.T) {
	var asked, authorization string
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked, authorization = r.URL.RequestURI(), r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"SecretList","items":[{"data":{"a":"Yg=="},"metadata":{"name":"a"}}]}`))
	}))
	defer upstream.Close()
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	writeKubeconfig(t, kubeconfig, upstream.URL, "test-token")

	proxy, err := StartWith(kubeconfig, intercept.Interceptor{
		Name: "the proxy", Evaluate: evaluate,
		Request:  `request.merge({"query": request.query.merge({"limit": 5})})`,
		Response: `request.toJSON().contains("test-token") ? test.Fail(["seen"]) : response.merge({"body": response.body.merge({"items": response.body.items.map(i, i.omit(["data"]))})})`,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	resp, err := http.Get(proxy.URL() + "/api/v1/secrets")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if want := `{"items":[{"metadata":{"name":"a"}}],"kind":"SecretList"}`; string(body) != want {
		t.Errorf("body %s, want %s", body, want)
	}
	if asked != "/api/v1/secrets?limit=5" || authorization != "Bearer test-token" {
		t.Errorf("sent %s with %q", asked, authorization)
	}
}
