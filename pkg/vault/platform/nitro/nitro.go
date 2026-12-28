// Package nitro is a vault on a machine that AWS's hardware measures. KMS has the
// key of its shares, and lets only a measured machine use it.
package nitro

import (
	"context"
	"crypto/ecdh"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	ststypes "github.com/aws/aws-sdk-go-v2/service/sts/types"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/executor"
	"github.com/flanksource/telltale/pkg/vault/observe"
)

// Platform is the machine that this runs on.
type Platform struct {
	Machine attest.Machine
	Config  aws.Config
}

var _ executor.Platform = Platform{}

// Offer has the hypervisor sign the claim with the machine's measurements.
func (p Platform) Offer(ctx context.Context, claim []byte, _ time.Duration) ([]byte, error) {
	return p.Machine.Attest(ctx, attest.Claims{UserData: claim})
}

// ShareKey is in KMS.
func (p Platform) ShareKey(ctx context.Context, member *vault.Member) (ecdh.KeyExchanger, error) {
	public, err := ecdh.P256().NewPublicKey(member.ShareKey)
	if err != nil {
		return nil, err
	}
	return &attest.KMSKey{Context: ctx, Client: kms.NewFromConfig(p.Config), ID: member.AWS.Key, Machine: p.Machine, Public: public}, nil
}

// Prove says what runs here, in whose account, and gives credentials for the
// observer to look for itself.
func (p Platform) Prove(ctx context.Context, c executor.Challenged) (*vault.Proof, error) {
	client := sts.NewFromConfig(p.Config)
	token, err := client.GetWebIdentityToken(ctx, &sts.GetWebIdentityTokenInput{Audience: []string{vault.Audience(c.By)}, SigningAlgorithm: aws.String("ES384"), DurationSeconds: aws.Int32(300),
		Tags: []ststypes.Tag{{Key: aws.String(attest.NonceTag), Value: aws.String(string(c.Challenge.Nonce))}}})
	if err != nil {
		return nil, err
	}
	// The observer waits for its probe first, and may then have much to read. An
	// hour is the most that AWS gives to who has a role already.
	assumed, err := client.AssumeRole(ctx, &sts.AssumeRoleInput{RoleArn: &c.Member.AWS.ObserverRole, RoleSessionName: aws.String(strings.ReplaceAll(c.By, "/", "@")), DurationSeconds: aws.Int32(int32(time.Hour.Seconds()))})
	if err != nil {
		return nil, err
	}
	proof := &vault.Proof{Token: aws.ToString(token.WebIdentityToken)}
	if proof.Document, err = p.Machine.Attest(ctx, attest.Claims{Nonce: c.Challenge.Nonce, UserData: vault.ProofData(c.Challenge, proof.Token, c.SignKey)}); err != nil {
		return nil, err
	}
	given := assumed.Credentials
	proof.Credentials, err = observe.SealCredentials(c.Challenge.Key, vault.Credentials{AccessKeyID: aws.ToString(given.AccessKeyId), SecretAccessKey: aws.ToString(given.SecretAccessKey), SessionToken: aws.ToString(given.SessionToken)})
	return proof, err
}
