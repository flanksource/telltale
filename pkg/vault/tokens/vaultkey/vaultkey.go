// Package vaultkey issues tokens with a secret of a telltale vault, which nobody can
// read. Each token is a request that enough holders of the policy have to approve, so
// a context should leave them time for that.
package vaultkey

import (
	"context"
	"crypto"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/operation/sign"
)

// Use is one operation of a secret, and why somebody wants it done.
type Use struct {
	Secret    string
	Operation string
	Reason    string
	// Ask and Result are those of a network, as Through has them.
	Ask    func(context.Context, client.Wish) (*client.Asked, error)
	Result func(context.Context, *client.Asked) ([]byte, error)
	// Every is how often it looks for the result, 2 seconds unless it is given.
	Every time.Duration
}

// Through makes the requests of a use as a node.
func Through(node *vault.Node, use Use) Use {
	use.Ask = func(ctx context.Context, wish client.Wish) (*client.Asked, error) { return client.Ask(ctx, node, wish) }
	use.Result = func(ctx context.Context, asked *client.Asked) ([]byte, error) { return client.Result(ctx, node, asked) }
	return use
}

// do makes a request, and waits until it is done or refused.
func (u Use) do(ctx context.Context, input map[string]any, into any) error {
	asked, err := u.Ask(ctx, client.Wish{Secret: u.Secret, Operation: u.Operation, Input: input, Reason: u.Reason})
	if err != nil {
		return err
	}
	every := u.Every
	if every == 0 {
		every = 2 * time.Second
	}
	ctx, cancel := context.WithDeadlineCause(ctx, asked.Expires, errors.New("the request is over"))
	defer cancel()
	for {
		text, err := u.Result(ctx, asked)
		if err == nil {
			if json.Unmarshal(text, into) != nil {
				return fmt.Errorf("request %s: %s of %s gives something else", asked.ID, u.Operation, u.Secret)
			}
			return nil
		}
		if !errors.Is(err, client.ErrNoResult) {
			return fmt.Errorf("request %s: %w", asked.ID, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("request %s: %w: %w", asked.ID, context.Cause(ctx), err)
		case <-time.After(every):
		}
	}
}

// Signer signs with a private key in a vault, by an operation of kind sign. It is a
// jwtissuer.Signer. Key is the public half, which whoever put the key there knows.
type Signer struct {
	Use
	Key crypto.PublicKey
}

func (s *Signer) Public() crypto.PublicKey { return s.Key }

func (s *Signer) Sign(ctx context.Context, digest []byte) ([]byte, error) {
	var made sign.Signature
	if err := s.do(ctx, map[string]any{"sha256": hex.EncodeToString(digest)}, &made); err != nil {
		return nil, err
	}
	return made.Signature, nil
}

// GitHub issues tokens of a GitHub App whose key is in a vault, by an operation of
// kind issue. The audience of one is the name of the repository that it opens. What it
// may do there is up to the policy.
type GitHub struct{ Use }

var _ keeper.TokenIssuer = (*GitHub)(nil)

func (g *GitHub) Issue(ctx context.Context, request keeper.TokenRequest) (*keeper.Token, error) {
	switch {
	case request.Audience == "":
		return nil, errors.New("a GitHub token is for a repository")
	case request.Subject != "" || len(request.Claims) > 0:
		return nil, errors.New("a GitHub token is about its app, and has no other subject or claims")
	}
	var made operation.Token
	if err := g.do(ctx, map[string]any{"repository": request.Audience}, &made); err != nil {
		return nil, err
	}
	left := time.Until(made.ExpiresAt)
	if made.Token == "" || left <= 0 {
		return nil, errors.New("the vault gave no token that still works")
	}
	if request.Lifetime > 0 && left > request.Lifetime {
		return nil, fmt.Errorf("the token of GitHub lasts %s, and may last %s", left.Round(time.Second), request.Lifetime)
	}
	return &keeper.Token{Value: made.Token, ExpiresAt: made.ExpiresAt}, nil
}
