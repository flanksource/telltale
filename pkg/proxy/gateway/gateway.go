// Package gateway stands in for Cloudflare's API. A CI job sends its workload
// identity token as its API token, and gets what Cedar policies allow done
// with the real one.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/cloudflare"
	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/endpoint"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/intercept"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

const upstream = "https://api.cloudflare.com"

// Options are what a gateway is made of.
type Options struct {
	Account string
	// Worker is the one this gateway runs as. Requests that would change it
	// are refused, whatever Policies say.
	Worker   string
	Policies *cedar.Policies
	// Verify checks a caller's token.
	Verify func(raw string) (*identity.Caller, error)
	// Token is the real one. It is read for each request that needs it.
	Token func() (string, error)
	// Transport reaches Cloudflare. It must not follow redirects.
	Transport http.RoundTripper
	// Buckets are used directly, so the real token needs no access to R2.
	Buckets map[string]cloudflare.Bucket
	// Transform changes requests before Policies decide on them, and their
	// responses. Evaluate runs it.
	Transform *policy.HTTPTransform
	Evaluate  intercept.Evaluate
	Log       func(Entry)
}

// Entry is one line of the log: a decision, and then its result. It never
// holds a token or a body.
type Entry struct {
	Event  string             `json:"event"`
	Caller map[string]string  `json:"caller,omitempty"`
	Method string             `json:"method"`
	Path   string             `json:"path"`
	Allow  bool               `json:"allow"`
	Access *cloudflare.Access `json:"access,omitempty"`
	Rules  []string           `json:"rules,omitempty"`
	Reason string             `json:"reason,omitempty"`
	Status int                `json:"status,omitempty"`
}

type gateway struct {
	Options
	dispatcher *egress.Dispatcher
}

// New is a gateway to one account.
func New(options Options) (http.Handler, error) {
	g := &gateway{Options: options}
	connect := func(endpoint.Policy) (egress.Upstream, error) {
		return egress.Upstream{
			Type: "cloudflare", URL: upstream,
			Transport: func() (http.RoundTripper, error) {
				return cloudflare.AttachBuckets(authenticated{g}, options.Account, options.Buckets), nil
			},
			Cloudflare: &egress.Cloudflare{Account: options.Account, Policies: options.Policies, Transform: options.Transform, Evaluate: options.Evaluate, Worker: options.Worker, DatabaseName: g.databaseName},
		}, nil
	}
	var err error
	g.dispatcher, err = egress.New(connect, []endpoint.Policy{{
		Name: "cloudflare", Connection: "connection://cloudflare", Inject: endpoint.Inject{Mode: endpoint.InjectReplace},
	}}, nil, nil)
	return g, err
}

// authenticated sends requests with the real token.
type authenticated struct{ *gateway }

func (a authenticated) RoundTrip(r *http.Request) (*http.Response, error) {
	token, err := a.Token()
	if err != nil {
		return nil, cloudflare.NotSent{Err: fmt.Errorf("read the Cloudflare token: %w", err)}
	}
	if token = strings.TrimSpace(token); token == "" {
		return nil, cloudflare.NotSent{Err: errors.New("the Cloudflare token is empty")}
	}
	r.Header.Set("Authorization", "Bearer "+token)
	return a.Transport.RoundTrip(r)
}

// databaseName asks Cloudflare what a D1 database is called.
func (g *gateway) databaseName(ctx context.Context, id string) (string, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream+"/client/v4/accounts/"+g.Account+"/d1/database/"+url.PathEscape(id), nil)
	if err != nil {
		return "", err
	}
	r.Header.Set("User-Agent", "telltale")
	response, err := authenticated{g}.RoundTrip(r)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound {
		return "", nil
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the answer has status %d", response.StatusCode)
	}
	var found struct {
		Result struct {
			UUID string `json:"uuid"`
			Name string `json:"name"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&found); err != nil {
		return "", errors.New("the answer is not JSON")
	}
	if found.Result.UUID != id {
		return "", errors.New("the answer is about another database")
	}
	return found.Result.Name, nil
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = "https", strings.TrimPrefix(upstream, "https://")
	entry := Entry{Event: "decision", Method: r.Method, Path: r.URL.Path}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		g.refuse(w, entry, http.StatusUnauthorized, "send a workload identity token as the API token")
		return
	}
	caller, err := g.Verify(token)
	if err != nil {
		g.refuse(w, entry, http.StatusUnauthorized, "the token was not accepted: "+err.Error())
		return
	}
	entry.Caller = describe(caller)
	decision := g.dispatcher.Decide(caller, r)
	entry.Access, entry.Rules = decision.Access, decision.Rules
	if decision.Status != 0 {
		drain(r.Body)
		if entry.Reason = decision.Reason; decision.Cause != nil {
			entry.Reason = decision.Cause.Error()
		}
		entry.Status = decision.Status
		g.Log(entry)
		answer(w, decision.Status, decision.Reason)
		return
	}
	entry.Allow = true
	g.Log(entry)
	g.send(w, entry, decision.Via(nil), decision.Upstream)
}

// maxDrained covers the uploads Wrangler makes.
const maxDrained = 32 << 20

// drain takes in the rest of a refused body. Answered while still sending, a
// client may see a closed connection instead of the reason.
func drain(body io.Reader) {
	if body != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(body, maxDrained))
	}
}

func (g *gateway) send(w http.ResponseWriter, entry Entry, transport http.RoundTripper, r *http.Request) {
	entry.Event = "result"
	response, err := transport.RoundTrip(r)
	if err != nil {
		entry.Status, entry.Reason = http.StatusBadGateway, "outcome unknown: "+err.Error()
		told := "the request was allowed, but it failed, so Cloudflare may or may not have done it"
		var unsent cloudflare.NotSent
		var failure *intercept.Failure
		if errors.As(err, &failure) {
			entry.Reason, told = failure.Error(), "the request was allowed and sent, but the answer could not be changed as the gateway says, so Cloudflare may have done it"
		} else if errors.As(err, &unsent) {
			entry.Reason, told = unsent.Error(), "the request was allowed, but the gateway could not send it, so nothing was changed"
		}
		g.Log(entry)
		answer(w, entry.Status, told)
		return
	}
	defer response.Body.Close()
	entry.Status = response.StatusCode
	g.Log(entry)
	if kind := response.Header.Get("Content-Type"); kind != "" {
		w.Header().Set("Content-Type", kind)
	}
	w.WriteHeader(response.StatusCode)
	// The status is sent and logged; a reader that left needs no more.
	_, _ = io.Copy(w, response.Body)
}

func (g *gateway) refuse(w http.ResponseWriter, entry Entry, status int, reason string) {
	entry.Status, entry.Reason = status, reason
	g.Log(entry)
	answer(w, status, reason)
}

// answer is a failure in Cloudflare's own shape, so Wrangler prints why.
func answer(w http.ResponseWriter, status int, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": false, "result": nil, "messages": []any{},
		"errors": []any{map[string]any{"code": status, "message": "telltale gateway: " + reason}},
	})
}

func describe(caller *identity.Caller) map[string]string {
	known := map[string]string{"sub": caller.Subject}
	for _, name := range []string{"repository", "workflow_ref", "ref", "environment", "event_name", "actor", "run_id", "run_attempt"} {
		if value, ok := caller.Claims[name].(string); ok {
			known[name] = value
		}
	}
	return known
}
