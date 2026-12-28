// Package pod is a vault in a Kubernetes pod. Its cluster signs which service
// account it has. The key of its shares is a file on its volume, so whoever
// administers the cluster could use it.
package pod

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"errors"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/cluster"
	"github.com/flanksource/telltale/pkg/vault/executor"
)

// Platform is the pod that this runs in.
type Platform struct {
	API   cluster.API
	Self  attest.Pod
	Share *ecdh.PrivateKey
}

var _ executor.Platform = Platform{}

// Offer is a token that is good for this claim alone.
func (p Platform) Offer(ctx context.Context, claim []byte, open time.Duration) ([]byte, error) {
	token, err := p.API.Evidence(ctx, p.Self, vault.ClusterAudience(claim), open)
	return []byte(token), err
}

// ShareKey is the one on the volume.
func (p Platform) ShareKey(_ context.Context, member *vault.Member) (ecdh.KeyExchanger, error) {
	if !bytes.Equal(member.ShareKey, p.Share.PublicKey().Bytes()) {
		return nil, errors.New("this vault was enrolled with another key for its shares than the one on its volume")
	}
	return p.Share, nil
}

// Prove says which pod this is. The observer asks the cluster itself what it runs.
func (p Platform) Prove(ctx context.Context, c executor.Challenged) (*vault.Proof, error) {
	token, err := p.API.Evidence(ctx, p.Self, vault.ClusterAudience(vault.ProofData(c.Challenge, "", c.SignKey)), 0)
	if err != nil {
		return nil, err
	}
	return &vault.Proof{Token: token}, nil
}
