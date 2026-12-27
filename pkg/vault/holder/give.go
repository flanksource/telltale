package holder

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/envelope"
)

// Share is what a holder sends to an executor.
type Share struct {
	Offer    string            `json:"offer"`
	Released envelope.Released `json:"released"`
}

// Offers are those for the request, the latest first.
func (c *Case) Offers() (ids []string) {
	for id, offer := range c.State.Offers {
		if offer.Body.Request == c.Request.ID {
			ids = append(ids, id)
		}
	}
	slices.SortFunc(ids, func(a, b string) int {
		return int(c.State.Offers[b].Where.Index - c.State.Offers[a].Where.Index)
	})
	return ids
}

// Audience are the organizations that a request concerns.
func (c *Case) Audience() []string { return c.Quorum.Policy.Spec.Organizations }

// Give opens the share of who runs the node, records that it did, and only then
// has something to send.
func (c *Case) Give(ctx context.Context, node *vault.Node, key ecdh.KeyExchanger, offerID string) (*Share, error) {
	released, err := c.Release(ctx, node.Signer.Name, key, offerID)
	if err != nil {
		return nil, err
	}
	if _, err := node.State(ctx, vault.KindRelease, c.Audience(), vault.Release{Request: c.Request.ID, Offer: offerID, Share: vault.ShareHash(*released)}); err != nil {
		return nil, err
	}
	return &Share{Offer: offerID, Released: *released}, nil
}

// Refuse records why somebody does not agree.
func (c *Case) Refuse(ctx context.Context, node *vault.Node, reason string) error {
	_, err := node.State(ctx, vault.KindRefusal, c.Audience(), vault.Refusal{Request: c.Request.ID, Reason: reason})
	return err
}

// Send gives a share to the executor that made its offer.
func (c *Case) Send(ctx context.Context, client *http.Client, share *Share) error {
	executor := c.State.Members[c.State.Offers[share.Offer].By]
	if executor == nil {
		return fmt.Errorf("the executor of offer %s is gone", share.Offer)
	}
	body, err := json.Marshal(share)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(executor.URL, "/")+"/v1/shares", bytes.NewReader(body))
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusNoContent {
		answer, _ := io.ReadAll(io.LimitReader(response.Body, 1<<16))
		return fmt.Errorf("%s does not take the share: status %d: %s", executor.ID(), response.StatusCode, bytes.TrimSpace(answer))
	}
	return nil
}
