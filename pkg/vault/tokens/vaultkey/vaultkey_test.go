package vaultkey_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/secret/keeper"
	"github.com/flanksource/commons-db/secret/keeper/jwtissuer"

	"github.com/flanksource/telltale/pkg/vault/client"
	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/operation/sign"
	"github.com/flanksource/telltale/pkg/vault/tokens/vaultkey"
)

func TestVaultKey(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Tokens of a vault")
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

var _ = Describe("a token issuer with a secret of a vault", func() {
	ctx := context.Background()
	var (
		wish    client.Wish
		answers []error
		result  any
		use     vaultkey.Use
	)
	BeforeEach(func() {
		answers, result = nil, nil
		use = vaultkey.Use{Secret: "token-key", Operation: "sign", Reason: "deploy v1.4.0", Every: time.Millisecond,
			Ask: func(_ context.Context, w client.Wish) (*client.Asked, error) {
				wish = w
				return &client.Asked{ID: "r1", Expires: time.Now().Add(time.Minute)}, nil
			},
			// Holders take their time, or refuse.
			Result: func(context.Context, *client.Asked) ([]byte, error) {
				if len(answers) > 0 {
					err := answers[0]
					answers = answers[1:]
					return nil, err
				}
				return json.Marshal(result)
			}}
	})

	It("signs tokens once enough holders agreed", func() {
		key := must(rsa.GenerateKey(rand.Reader, 2048))
		answers = []error{client.ErrNoResult, fmt.Errorf("%w, and it was refused by acme/bob-iphone: no", client.ErrNoResult)}
		answer := use.Result
		use.Result = func(ctx context.Context, asked *client.Asked) ([]byte, error) {
			digest := must(hex.DecodeString(wish.Input["sha256"].(string)))
			result = sign.Signature{Signature: must(key.Sign(rand.Reader, digest, crypto.SHA256))}
			return answer(ctx, asked)
		}
		issuer := must(jwtissuer.New(jwtissuer.Options{Issuer: "https://tokens.example.com", Signer: &vaultkey.Signer{Use: use, Key: key.Public()}}))
		token := must(issuer.Issue(ctx, keeper.TokenRequest{Subject: "deploy", Audience: "sts.amazonaws.com", Lifetime: time.Minute}))
		must(jwt.Parse(token.Value, func(*jwt.Token) (any, error) { return key.Public(), nil }, jwt.WithValidMethods([]string{"RS256"})))
		Expect([]string{wish.Secret, wish.Operation, wish.Reason}).To(Equal([]string{"token-key", "sign", "deploy v1.4.0"}))
	})

	It("gives tokens of a GitHub App for one repository", func() {
		until := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
		result = operation.Token{Token: "ghs_x", ExpiresAt: until}
		issuer := &vaultkey.GitHub{Use: use}
		Expect(issuer.Issue(ctx, keeper.TokenRequest{Audience: "deploy"})).To(Equal(&keeper.Token{Value: "ghs_x", ExpiresAt: until}))
		Expect(wish.Input).To(Equal(map[string]any{"repository": "deploy"}))

		_, err := issuer.Issue(ctx, keeper.TokenRequest{Audience: "deploy", Lifetime: time.Minute})
		Expect(err).To(MatchError(ContainSubstring("may last 1m0s")))
		_, err = issuer.Issue(ctx, keeper.TokenRequest{Audience: "deploy", Subject: "alice"})
		Expect(err).To(MatchError(ContainSubstring("no other subject")))
	})

	It("ends when the request is refused, or nobody answers in time", func() {
		answers = []error{errors.New("refused by acme/cloud: the policy does not allow it")}
		_, err := (&vaultkey.GitHub{Use: use}).Issue(ctx, keeper.TokenRequest{Audience: "deploy"})
		Expect(err).To(MatchError(ContainSubstring("request r1: refused by acme/cloud")))

		use.Result = func(context.Context, *client.Asked) ([]byte, error) { return nil, client.ErrNoResult }
		short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		_, err = (&vaultkey.GitHub{Use: use}).Issue(short, keeper.TokenRequest{Audience: "deploy"})
		Expect(err).To(And(MatchError(context.DeadlineExceeded), MatchError(client.ErrNoResult)))
	})
})
