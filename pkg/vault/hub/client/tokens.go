package client

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
	"github.com/flanksource/telltale/pkg/vault/operation"
)

// AppleAudience is who the tokens of Apple are for, also those for its sandbox.
const AppleAudience = "https://api.push.apple.com"

// early is how long before the end of a token it asks for another.
const early = 20 * time.Minute

// apart is how much the clocks of a program and the hub can differ.
const apart = time.Minute

// Apple issues tokens for Apple's push service, with a key that only the offline hub
// has. It uses one until it is nearly over, also while the hub is away.
type Apple struct {
	Hub    *Hub
	Secret string
	// Now is time.Now, but for tests.
	Now func() time.Time

	mu    sync.Mutex
	token *keeper.Token
	tried time.Time
}

// GitHub issues tokens of a GitHub App whose key only the offline hub has. The
// audience of one is the name of the repository that it opens.
type GitHub struct {
	Hub    *Hub
	Secret string
}

var _, _ keeper.TokenIssuer = (*Apple)(nil), (*GitHub)(nil)

func (h *Hub) issue(ctx context.Context, secret string, input map[string]any) (*keeper.Token, error) {
	var given operation.Token
	if err := h.Do(ctx, secrets.Issue, secrets.Ask{Name: secret, Input: input}, &given); err != nil {
		return nil, err
	}
	if given.Token == "" || given.ExpiresAt.IsZero() {
		return nil, errNothing
	}
	return &keeper.Token{Value: given.Token, ExpiresAt: given.ExpiresAt}, nil
}

func within(token *keeper.Token, now time.Time, lifetime time.Duration) error {
	if left := token.ExpiresAt.Sub(now); lifetime > 0 && left > lifetime+apart {
		return fmt.Errorf("the token lasts %s, and may last %s", left.Round(time.Second), lifetime)
	}
	return nil
}

// Issue gives the token that is in use, or a new one.
func (a *Apple) Issue(ctx context.Context, request keeper.TokenRequest) (*keeper.Token, error) {
	switch {
	case request.Audience != AppleAudience:
		return nil, fmt.Errorf("a token of Apple is for %s, not %q", AppleAudience, request.Audience)
	case request.Subject != "" || len(request.Claims) > 0:
		return nil, errors.New("a token of Apple is about its team, and has no other subject or claims")
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	at := now()
	works := a.token != nil && at.Before(a.token.ExpiresAt)
	if !works || a.token.ExpiresAt.Sub(at) < early && at.Sub(a.tried) >= refresh {
		a.tried = at
		token, err := a.Hub.issue(ctx, a.Secret, nil)
		switch {
		case err == nil:
			a.token = token
		case !works:
			return nil, err
		}
	}
	if err := within(a.token, at, request.Lifetime); err != nil {
		return nil, err
	}
	given := *a.token
	return &given, nil
}

// Issue asks for a new token each time.
func (g *GitHub) Issue(ctx context.Context, request keeper.TokenRequest) (*keeper.Token, error) {
	switch {
	case request.Audience == "":
		return nil, errors.New("a GitHub token is for a repository")
	case request.Subject != "" || len(request.Claims) > 0:
		return nil, errors.New("a GitHub token is about its app, and has no other subject or claims")
	}
	token, err := g.Hub.issue(ctx, g.Secret, map[string]any{"repository": request.Audience})
	if err != nil {
		return nil, err
	}
	if err := within(token, time.Now(), request.Lifetime); err != nil {
		return nil, err
	}
	return token, nil
}
