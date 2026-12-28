package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/mcp"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// Target is where the requests of a role go.
type Target struct {
	// Role is its name, and Kind the type of what it opens.
	Role, Kind string
	// Credential is the name of what the requests are sent with, or empty for none.
	Credential string
	Address    *url.URL
}

// Origin is the only place that a credential for the target may go.
func (t Target) Origin() string { return t.Address.Scheme + "://" + t.Address.Host }

// Upstreams have what sends the requests of each role, with a credential of its own.
type Upstreams interface {
	// Upstream is asked for each request, also one that is refused afterwards, so it
	// must not look for a credential yet. Its error says why the role cannot be served,
	// which callers are told. What it gives must not follow redirects, and has a
	// *Failure for a request that no server has seen.
	Upstream(Target) (http.RoundTripper, error)
}

// Failure is the error of an upstream that says what the caller is told in place of an
// answer.
type Failure struct {
	Status int
	Told   string
	// Err is for the log, and holds no secret.
	Err error
}

func (f *Failure) Error() string { return f.Err.Error() }
func (f *Failure) Unwrap() error { return f.Err }

// target is where the role's requests go.
func (o *opened) target() (Target, error) {
	raw := o.upstream.Address
	if raw == "" {
		raw = egress.Address(o.kind)
	}
	address, err := url.Parse(raw)
	if err != nil {
		return Target{}, err
	}
	return Target{Role: o.role.Name, Kind: o.kind, Credential: o.upstream.Credential, Address: address}, nil
}

// Headers are upstreams that take a credential in one header, which is read for each
// request. They are for a gateway outside every cluster.
type Headers struct {
	// Origins are the only places that each credential may go, by its name.
	Origins map[string]string
	// Read reads one of Origins for a type of target.
	Read func(ctx context.Context, name, kind string) (mcp.Header, error)
	// Transport reaches the upstreams. It must not follow redirects.
	Transport http.RoundTripper
}

func (h Headers) Upstream(to Target) (http.RoundTripper, error) {
	if policy.IsService(to.Address.Hostname()) {
		return nil, fmt.Errorf("%s is a service of a Kubernetes cluster, which only a gateway in that cluster reaches", to.Address.Host)
	}
	if to.Credential == "" {
		return h.Transport, nil
	}
	if h.Origins[to.Credential] == "" {
		return nil, fmt.Errorf("CREDENTIALS does not have %s", to.Credential)
	}
	return headed{h, to}, nil
}

// headed sends the requests of one role.
type headed struct {
	Headers
	to Target
}

func (h headed) RoundTrip(r *http.Request) (*http.Response, error) {
	header, err := h.header(r.Context())
	if err != nil {
		return nil, &Failure{Status: http.StatusBadGateway, Told: "the request was allowed, but the gateway has no working credential for it, so nothing was sent", Err: err}
	}
	r = r.Clone(r.Context())
	r.Header.Set(header.Name, header.Prefix+strings.TrimSpace(header.Value))
	return h.Transport.RoundTrip(r)
}

// header goes only where whoever supplied it said, whatever address a policy has.
func (h headed) header(ctx context.Context) (mcp.Header, error) {
	name := h.to.Credential
	header, err := h.Read(ctx, name, h.to.Kind)
	switch {
	case err != nil:
		return mcp.Header{}, fmt.Errorf("the credential %s: %w", name, err)
	case header.Name == "" || strings.TrimSpace(header.Value) == "":
		return mcp.Header{}, fmt.Errorf("the credential %s is empty", name)
	case !strings.EqualFold(header.Origin, h.to.Origin()):
		return mcp.Header{}, fmt.Errorf("the credential %s is for %s, and not for %s", name, header.Origin, h.to.Address.Host)
	}
	return header, nil
}

// keys are the headers that callers and engines put a credential of theirs in.
var keys = []string{"Authorization", "X-Api-Key", "Cookie", "Proxy-Authorization"}

const refusedKey = "the service refused the gateway's own credential"

// sending sends the requests that an engine lets pass, without any credential of the
// caller's or the engine's. It keeps a Failure, which engines have no words for.
type sending struct {
	to http.RoundTripper
	// refuses makes a Failure of a 401, for an engine that would pass it on: a tool would
	// sign in again, which cannot help.
	refuses bool
	failed  *Failure
}

func (s *sending) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for _, name := range keys {
		r.Header.Del(name)
	}
	response, err := s.to.RoundTrip(r)
	if failed, is := errors.AsType[*Failure](err); is {
		s.failed = failed
	}
	if err == nil && s.refuses && response.StatusCode == http.StatusUnauthorized {
		_ = response.Body.Close()
		s.failed = &Failure{Status: http.StatusBadGateway, Told: refusedKey, Err: errors.New(refusedKey)}
		return nil, s.failed
	}
	return response, err
}

// told answers with the Failure of sending, if it has one, in place of the engine.
type told struct {
	http.Handler
	sending *sending
}

func (t told) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	t.Handler.ServeHTTP(&instead{ResponseWriter: w, sending: t.sending}, r)
}

type instead struct {
	http.ResponseWriter
	sending *sending
	done    bool
}

func (i *instead) Unwrap() http.ResponseWriter { return i.ResponseWriter }

func (i *instead) WriteHeader(status int) {
	if failed := i.sending.failed; failed != nil {
		i.done = true
		answer(i.ResponseWriter, failed.Status, credential.Refusal{Message: failed.Told})
		return
	}
	i.ResponseWriter.WriteHeader(status)
}

func (i *instead) Write(text []byte) (int, error) {
	if i.done {
		return len(text), nil
	}
	return i.ResponseWriter.Write(text)
}

// ReadFrom lets a Worker pass a stream on without its going through Go.
func (i *instead) ReadFrom(from io.Reader) (int64, error) {
	if i.done {
		return io.Copy(io.Discard, from)
	}
	return io.Copy(i.ResponseWriter, from)
}
