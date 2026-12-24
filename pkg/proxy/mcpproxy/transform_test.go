package mcpproxy

import (
	"context"
	"encoding/json/jsontext"
	"net/http"
	"strings"
	"testing"

	"github.com/flanksource/telltale/pkg/proxy/intercept"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func evaluate(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
	return transform.Evaluate(expression, variables)
}

// A transform changes the request before the injected headers are added, so it
// never sees them, and a request that it refuses is not sent.
func TestTransformsBeforeInjecting(t *testing.T) {
	upstream, got := startUpstream(t)
	proxy, err := StartWith("acme", upstream.URL+"/mcp", map[string]string{"X-Acme-Tenant": "tenant-x"}, intercept.Interceptor{
		Name: "the proxy", Evaluate: evaluate,
		Request: `request.toJSON().contains("tenant-x") || request.body.method != "tools/call" ? test.Fail(["no"]) : request.merge({"body": request.body.merge({"id": 2})})`,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	post := func(method string) int {
		t.Helper()
		resp, err := http.Post(proxy.URL(), "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"`+method+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if status := post("tools/call"); status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	sent := <-got
	if sent.header.Get("X-Acme-Tenant") != "tenant-x" || sent.body != `{"id":2,"jsonrpc":"2.0","method":"tools/call"}` {
		t.Errorf("sent %s with %v", sent.body, sent.header)
	}
	if status := post("resources/read"); status != http.StatusForbidden || len(got) != 0 {
		t.Errorf("status %d, %d sent", status, len(got))
	}
}
