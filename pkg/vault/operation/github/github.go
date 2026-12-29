// Package github issues tokens of a GitHub App with the app's private key.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Operation is an app, and what its tokens may do.
type Operation struct{ policy.GitHub }

func (o *Operation) Kind() policy.OperationKind { return policy.Issue }

// Do gets a token for the input repository alone, which lasts an hour.
func (o *Operation) Do(ctx context.Context, use operation.Use) (any, error) {
	repository, err := use.Text("repository")
	if err != nil {
		return nil, err
	}
	key, err := use.PrivateKey()
	if err != nil {
		return nil, err
	}
	now := use.Now()
	assertion, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": o.AppID, "iat": now.Add(-time.Minute).Unix(), "exp": now.Add(5 * time.Minute).Unix()}).SignedString(key)
	if err != nil {
		return nil, err
	}
	return o.exchange(ctx, use, repository, assertion)
}

// exchange gets a token for what proves that somebody is the app.
func (o *Operation) exchange(ctx context.Context, use operation.Use, repository, assertion string) (any, error) {
	body, err := json.Marshal(map[string]any{"repositories": []string{repository}, "permissions": o.Permissions})
	if err != nil {
		return nil, err
	}
	api := o.API
	if api == "" {
		api = "https://api.github.com"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(api, "/")+"/app/installations/"+url.PathEscape(o.InstallationID)+"/access_tokens", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("Authorization", "Bearer "+assertion)
	status, answer, err := use.Send(request)
	if err != nil {
		return nil, err
	}
	if status != http.StatusCreated {
		return nil, fmt.Errorf("GitHub gives no token: status %d", status)
	}
	var token operation.Token
	if err := json.Unmarshal(answer, &token); err != nil || token.Token == "" {
		return nil, errors.New("GitHub gives no token that can be read")
	}
	return &token, nil
}
