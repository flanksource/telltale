package credproxy

import (
	"context"
	"encoding/json/jsontext"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/flanksource/commons-db/types"

	"github.com/flanksource/telltale/pkg/proxy/intercept"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

func evaluate(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
	return transform.Evaluate(expression, variables)
}

// A transform changes the request before its scope is checked and before the
// credential is put in, and it sees neither the credential nor its placeholder.
func TestTransformsAScopedRequestWithoutItsCredential(t *testing.T) {
	w := newWorld(t, "s3cret")
	w.handler.Grants[0].Headers = append(w.handler.Grants[0].Headers, HeaderGrant{Name: "X-Own", Value: types.EnvVar{ValueStatic: "0ther"}})
	w.handler.Transform = intercept.Interceptor{
		Name: "the proxy", Evaluate: evaluate,
		Request:  `request.toJSON().contains("` + PlaceholderPrefix + `") ? test.Fail(["seen"]) : request.merge({"path": "/repos/acme/new"})`,
		Response: `request.toJSON().contains("0ther") ? test.Fail(["seen"]) : response.merge({"headers": response.headers.merge({"x-seen": "yes"})})`,
	}
	own := w.handler.Grants[0].Placeholder("X-Own")
	resp := w.do(t, "GET", w.upstream.URL+"/elsewhere", map[string]string{"Authorization": w.grant.Placeholder("Authorization"), "X-Own": own}, "")
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || resp.Header.Get("X-Seen") != "yes" {
		t.Fatalf("status %d, headers %v, body %s", resp.StatusCode, resp.Header, body)
	}
	if got := w.requests[0].URL.Path; got != "/repos/acme/new" {
		t.Errorf("sent to %s", got)
	}
	if got := w.headers[0]; got.Get("Authorization") != "s3cret" || got.Get("X-Own") != "0ther" {
		t.Errorf("credentials were not put in: %v", got)
	}
}

func TestTransformCannotWidenAGrantOrHideAPlaceholder(t *testing.T) {
	for name, test := range map[string]struct{ transform, path, body, want string }{
		"out of scope":      {`request.merge({"path": "/repos/other/x"})`, "/repos/acme/x", "", "outside the grant's scope"},
		"hides placeholder": {`request.omit(["body"])`, "/repos/acme/x", PlaceholderPrefix, "exfiltration"},
		"fails":             {`test.Fail(["the reason"])`, "/repos/acme/x", "", "the proxy does not let this request through"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "s3cret")
			w.handler.Transform = intercept.Interceptor{Name: "the proxy", Evaluate: evaluate, Request: test.transform}
			resp := w.do(t, "POST", w.upstream.URL+test.path, nil, test.body)
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), test.want) {
				t.Errorf("status %d, body %s", resp.StatusCode, body)
			}
			if len(w.requests) != 0 {
				t.Error("it was sent")
			}
		})
	}
}

func TestResponseThatCannotBeChangedIsNotPassedOn(t *testing.T) {
	w := newWorld(t, "s3cret")
	w.handler.Transform = intercept.Interceptor{Name: "the proxy", Evaluate: evaluate, Response: `response.merge({"body": response.body.missing})`}
	resp := w.do(t, "GET", w.upstream.URL+"/repos/acme/x", nil, "")
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadGateway || strings.Contains(string(body), "upstream says hi") || !strings.Contains(string(body), "could not be changed") {
		t.Errorf("status %d, body %s", resp.StatusCode, body)
	}
}
