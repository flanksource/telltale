package credential

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// timeout is short, since somebody waits for the answer.
	timeout   = 8 * time.Second
	maxAnswer = 1 << 20
	// maxReason is how much is passed on of why an upstream refused.
	maxReason = 300
)

// Client asks an upstream for a credential. It follows no redirect, which could
// take a signature elsewhere.
func Client(transport http.RoundTripper) *http.Client {
	return &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Call is one to an upstream that answers in JSON.
type Call struct {
	Method string
	URL    string
	Bearer string
	Header map[string]string
	// JSON or Form is what is sent, if anything.
	JSON any
	Form url.Values
	// Secrets are what of it an error must not repeat, besides Bearer.
	Secrets []string
}

// Ask makes a call and decodes its answer, unless into is nil.
func Ask(ctx context.Context, transport http.RoundTripper, call Call, into any) error {
	r, err := call.request(ctx)
	if err != nil {
		return err
	}
	answer, err := Client(transport).Do(r)
	if err != nil {
		return err
	}
	defer func() { _ = answer.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(answer.Body, maxAnswer))
	if err != nil {
		return err
	}
	if answer.StatusCode < 200 || answer.StatusCode > 299 {
		return call.refusal(answer.StatusCode, body)
	}
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(body, into); err != nil {
		return errors.New("its answer is not the JSON it should be")
	}
	return nil
}

func (c Call) request(ctx context.Context) (*http.Request, error) {
	var sent []byte
	kind := ""
	switch {
	case c.JSON != nil:
		var err error
		if sent, err = json.Marshal(c.JSON); err != nil {
			return nil, err
		}
		kind = "application/json"
	case c.Form != nil:
		sent, kind = []byte(c.Form.Encode()), "application/x-www-form-urlencoded"
	}
	r, err := http.NewRequestWithContext(ctx, c.Method, c.URL, bytes.NewReader(sent))
	if err != nil {
		return nil, err
	}
	if kind != "" {
		r.Header.Set("Content-Type", kind)
	}
	if c.Bearer != "" {
		r.Header.Set("Authorization", "Bearer "+c.Bearer)
	}
	for name, value := range c.Header {
		r.Header.Set(name, value)
	}
	return r, nil
}

// refusal says what an upstream does, without what it was sent.
func (c Call) refusal(status int, body []byte) error {
	var told map[string]jsontext.Value
	_ = json.Unmarshal(body, &told)
	reason := ""
	for _, name := range []string{"error", "error_description", "message"} {
		var text string
		if json.Unmarshal(told[name], &text) == nil && text != "" {
			reason += ": " + text
		}
	}
	for _, secret := range append(c.Secrets, c.Bearer) {
		if secret != "" {
			reason = strings.ReplaceAll(reason, secret, "[removed]")
		}
	}
	reason = strings.Join(strings.Fields(reason), " ")
	return fmt.Errorf("it answered %d%.*s", status, maxReason, reason)
}
