package vaultconnection

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/flanksource/commons-db/connection/plugin"

	"github.com/flanksource/telltale/pkg/proxy/oauth"
)

const largestAnswer = 1 << 20

// exchange gets the broker's token for the hub, and keeps it in memory until shortly
// before it ends.
type exchange struct {
	endpoint, role, file string
	http                 *http.Client
	now                  func() time.Time

	// turn is held by whoever asks, so that many who need a token make one exchange.
	turn  chan struct{}
	kept  string
	until time.Time
}

func newExchange(e exchange, transport http.RoundTripper) *exchange {
	e.now, e.turn = time.Now, make(chan struct{}, 1)
	e.http = &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &e
}

// token is the kept one, or another if it is over or the hub refused it.
func (e *exchange) token(ctx context.Context, refused string) (string, error) {
	select {
	case e.turn <- struct{}{}:
		defer func() { <-e.turn }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if e.kept != "" && e.kept != refused && e.now().Before(e.until) {
		return e.kept, nil
	}
	e.kept = ""
	asked := e.now()
	got, err := e.ask(ctx)
	if err != nil {
		return "", err
	}
	lasts := time.Duration(got.Seconds) * time.Second
	e.kept, e.until = got.Access, asked.Add(lasts-min(time.Minute, lasts/4))
	return e.kept, nil
}

func (e *exchange) ask(ctx context.Context) (*oauth.Tokens, error) {
	// The platform replaces the file while the plugin runs.
	own, err := os.ReadFile(e.file)
	if err != nil {
		return nil, plugin.Refuse(plugin.ReasonUnavailable, "the token of this workload: %v", err)
	}
	form := url.Values{"grant_type": {oauth.GrantTypeExchange}, "audience": {oauth.RoleAudience + e.role},
		"subject_token": {strings.TrimSpace(string(own))}, "subject_token_type": {oauth.TokenTypeJWT}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := e.http.Do(request)
	if err != nil {
		return nil, plugin.Refuse(plugin.ReasonUnavailable, "the access broker: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(response.Body, largestAnswer))
	if err != nil {
		return nil, plugin.Refuse(plugin.ReasonUnavailable, "the access broker: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		return nil, e.refusal(response.StatusCode, answer)
	}
	var got oauth.Tokens
	if json.Unmarshal(answer, &got) != nil || got.Access == "" || got.Type != oauth.Bearer || got.Seconds < 1 {
		return nil, plugin.Refuse(plugin.ReasonUnavailable, "the access broker gave no bearer token that says when it ends for role %s", e.role)
	}
	return &got, nil
}

func (e *exchange) refusal(status int, answer []byte) error {
	var told struct {
		Code string `json:"error"`
		Text string `json:"error_description"`
	}
	if json.Unmarshal(answer, &told) != nil || told.Code == "" {
		return plugin.Refuse(plugin.ReasonUnavailable, "the access broker answered with status %d", status)
	}
	reason := plugin.ReasonUnavailable
	if status >= 400 && status < 500 {
		reason = plugin.ReasonDenied
	}
	return plugin.Refuse(reason, "the access broker gives no token for role %s: %s (%s)", e.role, told.Text, told.Code)
}
