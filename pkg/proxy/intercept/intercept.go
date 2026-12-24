// Package intercept changes HTTP requests and responses with the CEL
// expressions of a transform, for every proxy that reads them.
package intercept

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpguts"

	"github.com/flanksource/telltale/internal/jsonvalue"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Evaluate is the value of a CEL expression as JSON: pkg/proxy/transform in the
// same process, or behind a service where gomplate does not fit.
type Evaluate func(ctx context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error)

// Interceptor changes requests and responses. An expression that is empty
// changes nothing, and one that fails lets nothing pass.
type Interceptor struct {
	// Name says whose expressions these are, to who is refused by them.
	Name string
	// Request gives the request to send, and Response the one to answer with.
	Request, Response string
	Evaluate          Evaluate
	// Credentials are more headers that expressions neither see nor set, beside
	// those that Credential reports.
	Credentials []string
}

// About is what an expression learns beside the request and response.
type About struct {
	// Caller is who asked, or nil when the proxy does not check.
	Caller *identity.Caller
	// Endpoint is the endpoint that routes the request, if any.
	Endpoint string
}

// Failure is why an interceptor let nothing pass.
type Failure struct {
	name, part string
	cause      error
}

// Error is for the operator. It quotes an expression, but nothing that passed.
func (f *Failure) Error() string {
	return fmt.Sprintf("the %s transform of %s: %s", f.part, f.name, f.cause)
}

// Reply is for the caller, who is not told the rules.
func (f *Failure) Reply() string {
	if f.part == "request" {
		return f.name + " does not let this request through"
	}
	return "the server answered, but its answer could not be changed as " + f.name + " says"
}

// ReplyTo is what to tell a caller of err: a Failure's own reply, or err.
func ReplyTo(err error) string {
	var failure *Failure
	if errors.As(err, &failure) {
		return failure.Reply()
	}
	return err.Error()
}

// ChangeRequest is the request to send in place of r, which it leaves as it is
// but for its body. It returns r itself when there is nothing to change.
func (i Interceptor) ChangeRequest(r *http.Request, about About) (*http.Request, error) {
	if i.Request == "" {
		return r, nil
	}
	changed, err := i.changeRequest(r, about)
	if err != nil {
		return nil, &Failure{i.Name, "request", err}
	}
	return changed, nil
}

func (i Interceptor) changeRequest(r *http.Request, about About) (*http.Request, error) {
	given, err := i.describe(r)
	if err != nil {
		return nil, err
	}
	var content content
	if content, r.Body, err = readBody(r.Header, r.ContentLength, r.Body, false); err != nil {
		return nil, fmt.Errorf("the request cannot be read: %w", err)
	}
	content.describe(given)
	made, err := i.evaluate(r.Context(), i.Request, about, map[string]jsontext.Value{"request": given.write()})
	if err != nil {
		return nil, err
	}
	out := r.Clone(r.Context())
	out.RequestURI = ""
	if err := i.apply(out, given, made); err != nil {
		return nil, err
	}
	body, err := content.replace(made["body"], out.Header)
	if err != nil {
		return nil, err
	}
	if body != nil {
		out.Body, out.GetBody, out.ContentLength, out.TransferEncoding = body.instead(r.Body), body.reopen, body.size(), nil
	}
	return out, nil
}

// describe is what an expression sees of r, without its body.
func (i Interceptor) describe(r *http.Request) (object, error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, errors.New("the query cannot be read")
	}
	path := r.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	return object{
		"method": text(r.Method), "scheme": text(r.URL.Scheme), "host": text(r.URL.Host),
		"path": text(path), "query": several(query, nil), "headers": several(r.Header, i.hides),
	}, nil
}

// apply makes the line and the headers of a request what an expression made.
func (i Interceptor) apply(out *http.Request, given, made object) error {
	if err := made.only("method", "scheme", "host", "path", "query", "headers", "body", "unread"); err != nil {
		return err
	}
	for _, fixed := range []string{"scheme", "host"} {
		if value, ok := made[fixed]; ok && !jsonvalue.Same(given[fixed], value) {
			return fmt.Errorf("%s cannot be changed: a request goes where its caller sent it", fixed)
		}
	}
	method, err := made.text("method")
	if err != nil {
		return err
	}
	if !httpguts.ValidHeaderFieldName(method) || method == http.MethodConnect {
		return errors.New("its method is not one that can be sent")
	}
	out.Method = method
	if !jsonvalue.Same(given["path"], made["path"]) {
		path, err := made.text("path")
		if err != nil {
			return err
		}
		to, err := url.ParseRequestURI(path)
		if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "?#") {
			return errors.New("its path is not one that can be sent")
		}
		out.URL.Path, out.URL.RawPath = to.Path, to.RawPath
	}
	if !jsonvalue.Same(given["query"], made["query"]) {
		query, err := made.several("query")
		if err != nil {
			return err
		}
		out.URL.RawQuery = url.Values(query).Encode()
	}
	return i.applyHeaders(out.Header, given, made)
}

// changeResponse makes response what the caller gets. sent describes the
// request that it answers, which Around keeps.
func (i Interceptor) changeResponse(response *http.Response, r *http.Request, sent jsontext.Value, about About) error {
	given := object{"status": number(response.StatusCode), "headers": several(response.Header, i.hides)}
	bodiless := r.Method == http.MethodHead || !allowsBody(response.StatusCode)
	var content content
	if !bodiless || response.StatusCode < 200 {
		var err error
		if content, response.Body, err = readBody(response.Header, response.ContentLength, response.Body, endless(r, response)); err != nil {
			return fmt.Errorf("the response cannot be read: %w", err)
		}
	}
	content.describe(given)
	made, err := i.evaluate(r.Context(), i.Response, about, map[string]jsontext.Value{"response": given.write(), "request": sent})
	if err != nil {
		return err
	}
	if err := made.only("status", "headers", "body", "unread"); err != nil {
		return err
	}
	if !jsonvalue.Same(given["status"], made["status"]) {
		var status int
		if json.Unmarshal(made["status"], &status) != nil || status < 200 || status > 599 || response.StatusCode < 200 {
			return errors.New("its status is not one that can be sent")
		}
		response.StatusCode, response.Status = status, strconv.Itoa(status)+" "+http.StatusText(status)
	}
	if err := i.applyHeaders(response.Header, given, made); err != nil {
		return err
	}
	body, err := content.replace(made["body"], response.Header)
	if err != nil {
		return err
	}
	forbidden := r.Method == http.MethodHead || !allowsBody(response.StatusCode)
	if forbidden && (!bodiless && body == nil || body != nil && body.size() > 0) {
		return errors.New("a response with its status, or to its method, has no body")
	}
	if body == nil {
		return nil
	}
	response.Body, response.ContentLength, response.TransferEncoding, response.Trailer = body.instead(response.Body), body.size(), nil, nil
	response.Header.Set("Content-Length", strconv.FormatInt(body.size(), 10))
	return nil
}

func allowsBody(status int) bool {
	return status >= 200 && status != http.StatusNoContent && status != http.StatusNotModified
}

func (i Interceptor) evaluate(ctx context.Context, expression string, about About, variables map[string]jsontext.Value) (object, error) {
	if i.Evaluate == nil {
		return nil, errors.New("nothing here can evaluate it")
	}
	var err error
	if variables["caller"], err = Caller(about.Caller); err != nil {
		return nil, err
	}
	variables["endpoint"] = text(about.Endpoint)
	raw, err := i.Evaluate(ctx, expression, variables)
	if err != nil {
		return nil, err
	}
	var made object
	if err := json.Unmarshal(raw, &made); err != nil || made == nil {
		return nil, errors.New("its value is not an object")
	}
	for name, value := range made {
		if value.Kind() == jsontext.KindNull {
			delete(made, name)
		}
	}
	return made, nil
}

// Caller is the variable that tells an expression who asked. It has nothing
// when the proxy does not check.
func Caller(caller *identity.Caller) (jsontext.Value, error) {
	if caller == nil {
		return jsontext.Value(`{}`), nil
	}
	raw, err := json.Marshal(map[string]any{"issuer": caller.Provider, "subject": caller.Subject, "claims": caller.Claims}, json.Deterministic(true))
	if err != nil {
		return nil, errors.New("the caller's claims are not JSON")
	}
	return raw, nil
}

// Around sends requests through next, and has each of by change the response in
// turn, the last first: the first is the outermost.
func Around(next http.RoundTripper, about About, by ...Interceptor) http.RoundTripper {
	var changing []Interceptor
	for _, i := range by {
		if i.Response != "" {
			changing = append(changing, i)
		}
	}
	if len(changing) == 0 {
		return next
	}
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		sent := make([]jsontext.Value, len(changing))
		for n, i := range changing {
			given, err := i.describe(r)
			if err != nil {
				return nil, &Failure{i.Name, "response", err}
			}
			sent[n] = given.write()
		}
		// Go's transport then asks for a compressed response by itself, and
		// takes it apart again.
		r = r.Clone(r.Context())
		r.Header.Del("Accept-Encoding")
		response, err := next.RoundTrip(r)
		if err != nil {
			return nil, err
		}
		if response.Request == nil {
			response.Request = r
		}
		for n := len(changing) - 1; n >= 0; n-- {
			if err := changing[n].changeResponse(response, r, sent[n], about); err != nil {
				_ = response.Body.Close()
				return nil, &Failure{changing[n].Name, "response", err}
			}
		}
		return response, nil
	})
}

// RoundTripper changes requests before next sends them, and their responses,
// for a reverse proxy that decides nothing. next adds the credential, which the
// expressions then never see. What fails is answered: a request with 403, and a
// response with 502.
func (i Interceptor) RoundTripper(next http.RoundTripper) http.RoundTripper {
	if i.Request == "" && i.Response == "" {
		return next
	}
	return roundTripper(func(r *http.Request) (*http.Response, error) {
		changed, err := i.ChangeRequest(r, About{})
		if err != nil {
			if r.Body != nil {
				_ = r.Body.Close()
			}
			return refuse(r, http.StatusForbidden, err), nil
		}
		response, err := Around(next, About{}, i).RoundTrip(changed)
		var failure *Failure
		if errors.As(err, &failure) {
			return refuse(r, http.StatusBadGateway, err), nil
		}
		return response, err
	})
}

func refuse(r *http.Request, status int, err error) *http.Response {
	body := &stored{raw: []byte("telltale-proxy: " + ReplyTo(err) + "\n")}
	return &http.Response{
		StatusCode: status, Status: strconv.Itoa(status) + " " + http.StatusText(status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"text/plain; charset=utf-8"}}, Body: body.open(), ContentLength: body.size(), Request: r,
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
