// Package call makes one HTTP request with a secret in a header.
package call

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Operation is where the secret can be sent, and in which header.
type Operation struct{ policy.HTTP }

func (o *Operation) Kind() policy.OperationKind { return policy.Call }

// Answer is the result.
type Answer struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// address puts a path and its query below a URL. The policy's rules read the path
// as it is written, so there is only one way to write each.
func address(base, below string) (*url.URL, error) {
	target, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	plain, query, _ := strings.Cut(below, "?")
	if !strings.HasPrefix(plain, "/") || path.Clean(plain) != plain || strings.ContainsAny(plain, "%#\\") {
		return nil, errors.New("path has to be one below the policy's url, with nothing encoded, and no dots, double slashes or slash at its end")
	}
	if strings.Contains(query, "#") || needless(query) {
		return nil, errors.New("path has to be one below the policy's url, with nothing encoded in its query that need not be")
	}
	target.Path, target.RawPath, target.RawQuery = path.Join("/", target.Path, plain), "", query
	return target, nil
}

// needless reports whether a query encodes a character that means the same as it
// is, or in another way than usual.
func needless(query string) bool {
	for i := range len(query) {
		if query[i] != '%' {
			continue
		}
		code := query[i:min(i+3, len(query))]
		raw, err := hex.DecodeString(code[1:])
		if err != nil || len(raw) != 1 || code != "%20" && url.QueryEscape(string(raw)) != code {
			return true
		}
	}
	return false
}

// Do makes a request with the inputs method, path and body, below the URL.
func (o *Operation) Do(ctx context.Context, use operation.Use) (any, error) {
	method, err := use.Text("method")
	if err != nil {
		return nil, err
	}
	below, err := use.Text("path")
	if err != nil {
		return nil, err
	}
	target, err := address(o.URL, below)
	if err != nil {
		return nil, err
	}
	body, isText := use.Input["body"].(string)
	if use.Input["body"] != nil && !isText {
		return nil, errors.New("body has to be a text")
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set(o.Header, o.Prefix+string(bytes.TrimSpace(use.Secret)))
	status, answer, err := use.Send(request)
	if err != nil {
		return nil, err
	}
	if operation.Reveals(answer, use.Secret) {
		return nil, errors.New("the answer has the secret in it")
	}
	return &Answer{Status: status, Body: string(answer)}, nil
}
