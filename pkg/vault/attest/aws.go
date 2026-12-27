package attest

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/kms/types"

	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Identity is what AWS says in a token of the role that asked for it.
type Identity struct {
	Account  string
	Role     string
	Instance string
}

// Tokens verifies the tokens of an account's outbound identity federation.
type Tokens struct {
	verifier *identity.Verifier
}

// tokenClaims are where AWS puts what it knows of the caller.
const tokenClaims = "https://sts.amazonaws.com/"

// NewTokens trusts one account's issuer, for tokens meant for audience.
func NewTokens(issuer, audience string, roots *x509.CertPool) (*Tokens, error) {
	verifier, err := identity.New(identity.Config{Name: "aws", Issuer: issuer, Audience: audience}, identity.Transport(roots))
	if err != nil {
		return nil, err
	}
	return &Tokens{verifier: verifier}, nil
}

// Verify checks a token that was asked for with nonce as its tag.
func (t *Tokens) Verify(token, nonce string) (*Identity, error) {
	caller, err := t.verifier.Verify(token)
	if err != nil {
		return nil, fmt.Errorf("the AWS identity token: %w", err)
	}
	claims, ok := caller.Claims[tokenClaims].(map[string]any)
	if !ok {
		return nil, errors.New("the AWS identity token says nothing of its caller")
	}
	tags, _ := claims["request_tags"].(map[string]any)
	if got, _ := tags[NonceTag].(string); nonce == "" || got != nonce {
		return nil, errors.New("the AWS identity token is not for this challenge")
	}
	account, _ := claims["aws_account"].(string)
	instance, _ := claims["ec2_source_instance_arn"].(string)
	return &Identity{Account: account, Role: caller.Subject, Instance: instance}, nil
}

// NonceTag is the tag that carries an observer's challenge.
const NonceTag = "vault-nonce"

// KMSKey is a P-256 key in KMS that only an attested machine can use. It opens
// what envelope.SealTo sealed.
type KMSKey struct {
	Context context.Context
	Client  *kms.Client
	ID      string
	Machine Machine
	Public  *ecdh.PublicKey
}

// ReadKMSKey reads the public half of a key.
func ReadKMSKey(ctx context.Context, client *kms.Client, id string) (*ecdh.PublicKey, error) {
	answer, err := client.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: &id})
	if err != nil {
		return nil, err
	}
	return ParseP256(answer.PublicKey)
}

func (k *KMSKey) PublicKey() *ecdh.PublicKey { return k.Public }
func (k *KMSKey) Curve() ecdh.Curve          { return ecdh.P256() }

// ECDH has KMS derive the secret. KMS checks the measurements of this machine,
// and encrypts its answer to a key that only this call has.
func (k *KMSKey) ECDH(remote *ecdh.PublicKey) ([]byte, error) {
	ctx, cancel := context.WithTimeout(k.Context, 30*time.Second)
	defer cancel()
	ephemeral, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	public, err := x509.MarshalPKIXPublicKey(&ephemeral.PublicKey)
	if err != nil {
		return nil, err
	}
	document, err := k.Machine.Attest(ctx, Claims{PublicKey: public})
	if err != nil {
		return nil, err
	}
	point, err := x509.MarshalPKIXPublicKey(remote)
	if err != nil {
		return nil, err
	}
	answer, err := k.Client.DeriveSharedSecret(ctx, &kms.DeriveSharedSecretInput{
		KeyId: &k.ID, KeyAgreementAlgorithm: types.KeyAgreementAlgorithmSpecEcdh, PublicKey: point,
		Recipient: &types.RecipientInfo{AttestationDocument: document, KeyEncryptionAlgorithm: types.KeyEncryptionMechanismRsaesOaepSha256},
	})
	if err != nil {
		return nil, err
	}
	if len(answer.SharedSecret) > 0 || len(answer.CiphertextForRecipient) == 0 {
		return nil, errors.New("KMS answered in the clear, as if this machine were not attested")
	}
	return OpenCMS(answer.CiphertextForRecipient, ephemeral)
}

// ParseP256 reads a P-256 key from its SubjectPublicKeyInfo.
func ParseP256(der []byte) (*ecdh.PublicKey, error) {
	parsed, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(interface {
		ECDH() (*ecdh.PublicKey, error)
	})
	if !ok {
		return nil, fmt.Errorf("the key is a %T, not one on P-256", parsed)
	}
	point, err := key.ECDH()
	if err != nil {
		return nil, err
	}
	if point.Curve() != ecdh.P256() {
		return nil, errors.New("the key is not on P-256")
	}
	return point, nil
}
