package mcpproxy

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// A site that points its name at this computer can reach the proxy from a browser, and must
// not get a request with the credential that the proxy adds.
func TestRefusesTheNameOfAnotherSite(t *testing.T) {
	upstream, got := startUpstream(t)
	proxy, err := Start("acme", upstream.URL+"/mcp", map[string]string{"X-Acme-Tenant": "tenant-x"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(proxy.Close)
	request, err := http.NewRequest(http.MethodPost, proxy.URL(), strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	request.Host = "attacker.example"
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, response.Body)
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", response.StatusCode)
	}
	select {
	case <-got:
		t.Fatal("the request reached the upstream")
	default:
	}
}
