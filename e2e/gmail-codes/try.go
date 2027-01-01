package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/gateway"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/mcp"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

const (
	exampleSender = "no-reply@acme.example"
	gmail         = "https://gmailmcp.googleapis.com"
	broker        = "https://broker.invalid"
	address       = "https://gateway.invalid"
)

// readPolicy is the policy at path, for the codes of another sender.
func readPolicy(path, sender string) ([]access.AccessPolicy, error) {
	// It goes into a search and an expression.
	if parsed, err := mail.ParseAddress(sender); err != nil || parsed.Address != sender || strings.ContainsAny(sender, "\"\\ ()") {
		return nil, fmt.Errorf("%q is not a plain email address", sender)
	}
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	policies, err := access.Load(bytes.ReplaceAll(text, []byte(exampleSender), []byte(strings.ToLower(sender))))
	if err != nil {
		return nil, err
	}
	if len(policies) != 1 || len(policies[0].Spec.Roles) != 1 {
		return nil, fmt.Errorf("%s needs one policy with one role", path)
	}
	return policies, errors.Join(access.Validate(policies), policies[0].CheckTransforms(transform.Check))
}

// client is an MCP client of the gateway.
type client struct {
	gateway *gateway.Gateway
	path    string
	token   string
	session string
	// answer is the form of Gmail's last answer to a call, without what was in it.
	answer string
}

// connect has a gateway open the only role of policies, with a pass of a broker.
func connect(ctx context.Context, h *hub, policies []access.AccessPolicy, log io.Writer) (*client, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	signer, err := issuer.New(issuer.Options{Address: broker, Keys: []*rsa.PrivateKey{key}})
	if err != nil {
		return nil, err
	}
	published := httptest.NewRecorder()
	signer.ServeHTTP(published, httptest.NewRequest(http.MethodGet, broker+issuer.KeysPath, nil))
	trusted, err := identity.New(identity.Config{Name: "broker", Issuer: broker, Audience: address, JWKS: published.Body.String()}, nil)
	if err != nil {
		return nil, err
	}
	role := &policies[0].Spec.Roles[0]
	c := &client{path: "/" + role.Name + "/mcp"}
	if c.gateway, err = gateway.New(gateway.Options{
		Policies: policies,
		Verify:   func(_ context.Context, raw string) (*identity.Caller, error) { return trusted.Verify(raw) },
		Upstreams: gateway.Headers{Origins: map[string]string{role.MCP.Credential: gmail}, Transport: c,
			Read: func(ctx context.Context, _, _ string) (mcp.Header, error) {
				token, err := h.issue(ctx)
				if err != nil {
					return mcp.Header{}, err
				}
				return mcp.Header{Origin: gmail, Name: "Authorization", Prefix: "Bearer ", Value: token.Token, ExpiresAt: token.ExpiresAt}, nil
			}},
		Transform: func(_ context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error) {
			return transform.Evaluate(expression, variables)
		},
		Log: func(entry any) { _ = json.NewEncoder(log).Encode(entry) },
	}); err != nil {
		return nil, err
	}
	if err := c.gateway.Check(); err != nil {
		return nil, err
	}
	at, err := access.NewGateway(signer, address)
	if err != nil {
		return nil, err
	}
	digest, err := policies[0].RulesDigest(role)
	if err != nil {
		return nil, err
	}
	holder := &identity.Caller{Provider: "google", Subject: "me", Client: "gmail-codes", Claims: jwt.MapClaims{"email": "me@example.com", "email_verified": true}}
	issued, err := access.Issuers{Gateway: at}.Issue(ctx, access.Wanted{Role: role, Rules: digest, Access: credential.RemoteProxy, Holder: holder, Until: time.Now().Add(15 * time.Minute)})
	if err != nil {
		return nil, err
	}
	pass, err := credential.Read[credential.Session](*issued)
	if err != nil {
		return nil, err
	}
	c.token = pass.Token
	return c, nil
}

// RoundTrip reaches Gmail, and notes the form of its answer.
func (c *client) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	text, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err := errors.Join(err, response.Body.Close()); err != nil {
		return nil, err
	}
	response.Body = io.NopCloser(bytes.NewReader(text))
	c.answer = fmt.Sprintf("status %d, %s, %s", response.StatusCode, response.Header.Get("Content-Type"), form(payload(text)))
	return response, nil
}

// payload is the JSON of an answer that can be a stream of events, of which the last
// one counts.
func payload(text []byte) any {
	var value any
	if json.Unmarshal(text, &value) == nil {
		return value
	}
	for line := range strings.Lines(string(text)) {
		if data, is := strings.CutPrefix(line, "data:"); is {
			_ = json.Unmarshal([]byte(data), &value)
		}
	}
	return value
}

// form has the names of fields and no values, so that it can be shown to anybody.
func form(value any) string {
	switch value := value.(type) {
	case map[string]any:
		var fields []string
		for _, name := range slices.Sorted(maps.Keys(value)) {
			fields = append(fields, name+": "+form(value[name]))
		}
		return "{" + strings.Join(fields, ", ") + "}"
	case []any:
		if len(value) == 0 {
			return "[]"
		}
		return fmt.Sprintf("[%d of %s]", len(value), form(value[0]))
	case string:
		var inside map[string]any
		if json.Unmarshal([]byte(value), &inside) == nil {
			return "JSON text " + form(inside)
		}
		return "text"
	}
	return fmt.Sprintf("%T", value)
}

// ask sends one message, and gives the result in the gateway's answer.
func (c *client) ask(ctx context.Context, method string, params any) (json.RawMessage, error) {
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	notice := strings.HasPrefix(method, "notifications/")
	if !notice {
		message["id"] = 1
	}
	if params != nil {
		message["params"] = params
	}
	body, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, address+c.path, bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	if method != "initialize" {
		request.Header.Set("Mcp-Protocol-Version", protocol)
	}
	if c.session != "" {
		request.Header.Set("Mcp-Session-Id", c.session)
	}
	w := httptest.NewRecorder()
	c.gateway.ServeHTTP(w, request)
	if session := w.Header().Get("Mcp-Session-Id"); session != "" {
		c.session = session
	}
	if notice && w.Code < 300 {
		return nil, nil
	}
	var answer struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	text, err := json.Marshal(payload(w.Body.Bytes()))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(text, &answer); err != nil || answer.Error == nil && answer.Result == nil {
		return nil, fmt.Errorf("%s: status %d without a result", method, w.Code)
	}
	if answer.Error != nil {
		return nil, fmt.Errorf("%s: %s", method, answer.Error.Message)
	}
	return answer.Result, nil
}

const protocol = "2025-06-18"

// tried is what an agent gets.
type tried struct {
	Tools []string
	// Codes is the text of the answer to a search for all mail.
	Codes string
	// Refused is why no mail can be sent.
	Refused string
}

func (c *client) try(ctx context.Context) (*tried, error) {
	if _, err := c.ask(ctx, "initialize", map[string]any{"protocolVersion": protocol, "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "gmail-codes", "version": "0"}}); err != nil {
		return nil, err
	}
	if _, err := c.ask(ctx, "notifications/initialized", nil); err != nil {
		return nil, err
	}
	listed, err := c.ask(ctx, "tools/list", nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listed, &list); err != nil {
		return nil, err
	}
	got := &tried{}
	for _, tool := range list.Tools {
		got.Tools = append(got.Tools, tool.Name)
	}
	result, err := c.ask(ctx, "tools/call", map[string]any{"name": "search_threads", "arguments": map[string]any{"query": "in:anywhere", "pageSize": 50}})
	if err != nil {
		return nil, err
	}
	var called struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(result, &called); err != nil || len(called.Content) != 1 {
		return nil, errors.New("tools/call: the policy gave something else than one text")
	}
	if called.IsError {
		return nil, fmt.Errorf("tools/call: %s", called.Content[0].Text)
	}
	got.Codes = called.Content[0].Text
	searched := c.answer
	if _, err := c.ask(ctx, "tools/call", map[string]any{"name": "send_message", "arguments": map[string]any{}}); err == nil {
		return nil, errors.New("the gateway let a call of send_message through")
	} else {
		got.Refused = err.Error()
	}
	if c.answer != searched {
		return nil, errors.New("the gateway sent a call of send_message to Gmail")
	}
	return got, nil
}
