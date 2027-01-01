package kinds_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/operation"
	"github.com/flanksource/telltale/pkg/vault/operation/apns"
	"github.com/flanksource/telltale/pkg/vault/operation/call"
	"github.com/flanksource/telltale/pkg/vault/operation/kinds"
	"github.com/flanksource/telltale/pkg/vault/operation/sign"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

func TestKinds(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Operations with a secret")
}

func inPEM(key any) []byte {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	Expect(err).NotTo(HaveOccurred())
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

type failing struct{ sign.Operation }

func (*failing) Do(_ context.Context, use operation.Use) (any, error) {
	return nil, errors.New("could not use " + string(use.Secret))
}

var _ = Describe("an operation", func() {
	ctx := context.Background()
	const secret = "s3cret/with+signs"

	It("calls only below the policy's address, with the secret in one header", func() {
		var got []string
		answer := "ok"
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			got = append(got, r.Method+" "+r.URL.String()+" "+r.Header.Get("X-Key")+" "+string(body))
			if strings.HasSuffix(r.URL.Path, "/away") {
				http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
				return
			}
			_, _ = io.WriteString(w, answer)
		}))
		DeferCleanup(server.Close)
		to := &call.Operation{HTTP: policy.HTTP{URL: server.URL + "/v1/", Header: "X-Key", Prefix: "Key "}}
		do := func(path string, body any) (any, error) {
			return operation.Do(ctx, to, operation.Use{Secret: []byte(secret + "\n"), HTTP: server.Client(), Input: map[string]any{"method": "POST", "path": path, "body": body}})
		}
		Expect(do("/payments?limit=1", "hello")).To(Equal(&call.Answer{Status: 200, Body: "ok"}))
		Expect(do("/away", "hello")).To(HaveField("Status", http.StatusFound))
		Expect(got).To(Equal([]string{"POST /v1/payments?limit=1 Key " + secret + " hello", "POST /v1/away Key " + secret + " hello"}))
		// What a rule reads has to be what is sent.
		for _, path := range []string{"https://elsewhere.example/", "//elsewhere.example/", "/../admin", "/%2e%2e/admin", "/%70ayments", "/a//b", "/./a", "/a/", "a", "/a#b", "/a?%61dmin=1"} {
			_, err := do(path, "hello")
			Expect(err).To(MatchError(ContainSubstring("below the policy's url")), path)
		}
		Expect(got).To(HaveLen(2))
		Expect(do("/q?name=a%26b%20c", "hello")).To(HaveField("Status", http.StatusOK))
		Expect(got[2]).To(ContainSubstring("/v1/q?name=a%26b%20c "))
		_, err := do("/a", map[string]any{"amount": 1})
		Expect(err).To(MatchError("body has to be a text"))

		answer = strings.Repeat("a", 1<<20)
		Expect(do("/whole", "hello")).To(HaveField("Body", HaveLen(1<<20)))
		answer += "a"
		_, err = do("/more", "hello")
		Expect(err).To(MatchError(ContainSubstring("the answer is larger than 1 MiB")))

		for _, echo := range []string{secret, base64.StdEncoding.EncodeToString([]byte(secret)), hex.EncodeToString([]byte(secret)), "s3cret%2Fwith%2Bsigns"} {
			answer = "you sent " + echo
			_, err := do("/echo", "hello")
			Expect(err).To(MatchError("the answer has the secret in it"), echo)
		}
	})

	It("signs a digest, and nothing else", func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		digest := sha256.Sum256([]byte("a release"))
		do := func(secret []byte, input map[string]any) (any, error) {
			return operation.Do(ctx, &sign.Operation{}, operation.Use{Secret: secret, Input: input})
		}
		signed, err := do(inPEM(key), map[string]any{"sha256": hex.EncodeToString(digest[:])})
		Expect(err).NotTo(HaveOccurred())
		Expect(ecdsa.VerifyASN1(&key.PublicKey, digest[:], signed.(*sign.Signature).Signature)).To(BeTrue())
		for _, input := range []map[string]any{nil, {"sha256": "ab"}, {"sha256": 7}, {"sha256": strings.Repeat("zz", 32)}} {
			_, err := do(inPEM(key), input)
			Expect(err).To(HaveOccurred())
		}
		_, err = do([]byte("not a key"), map[string]any{"sha256": hex.EncodeToString(digest[:])})
		Expect(err).To(MatchError("the secret is not a private key in PEM"))
	})

	It("signs every digest of a list, or none", func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		do := func(list string) (any, error) {
			return operation.Do(ctx, &sign.Batch{}, operation.Use{Secret: inPEM(key), Input: map[string]any{"digests": list}})
		}
		names, list := []string{"app (arm64)", "app (x86_64)", "telltale (arm64)"}, ""
		for _, name := range names {
			list += fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(name)), name)
		}
		result, err := do(list)
		Expect(err).NotTo(HaveOccurred())
		signed := result.(*sign.Signatures)
		Expect(signed.Signatures).To(HaveLen(len(names)))
		for i, name := range names {
			digest := sha256.Sum256([]byte(name))
			Expect(signed.Signatures[i]).To(And(HaveField("Name", name), HaveField("SHA256", hex.EncodeToString(digest[:]))))
			Expect(rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signed.Signatures[i].Signature)).To(Succeed())
		}
		Expect(x509.ParsePKIXPublicKey(signed.PublicKey)).To(Equal(&key.PublicKey))

		result, err = do(list + "abcd  one that is wrong\n")
		Expect(err).To(MatchError(ContainSubstring("line 4")))
		Expect(result).To(BeNil())
	})

	It("never tells the secret in an error", func() {
		_, err := operation.Do(ctx, &failing{}, operation.Use{Secret: []byte(secret)})
		Expect(err).To(MatchError("the operation failed, with an error that has the secret in it"))
	})

	It("gives everybody one token for Apple, until it is half over or the key changes", func() {
		first, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		second, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		start := time.Now().Truncate(time.Second)
		apple := &apns.Operation{KeyID: "ABC123DEFG", TeamID: "TEAM123456"}
		issue := func(key any, after time.Duration) *operation.Token {
			given, err := operation.Do(ctx, apple, operation.Use{Secret: inPEM(key), Now: func() time.Time { return start.Add(after) }})
			ExpectWithOffset(1, err).NotTo(HaveOccurred())
			return given.(*operation.Token)
		}
		token := issue(first, 0)
		claims := jwt.MapClaims{}
		read, err := jwt.ParseWithClaims(token.Token, claims, func(*jwt.Token) (any, error) { return &first.PublicKey, nil }, jwt.WithValidMethods([]string{"ES256"}))
		Expect(err).NotTo(HaveOccurred())
		Expect(read.Header).To(HaveKeyWithValue("kid", "ABC123DEFG"))
		Expect(claims).To(Equal(jwt.MapClaims{"iss": "TEAM123456", "iat": float64(start.Unix())}))
		Expect(token.ExpiresAt).To(BeTemporally("==", start.Add(time.Hour)))

		Expect(issue(first, 29*time.Minute)).To(Equal(token))
		Expect(issue(second, 29*time.Minute).Token).NotTo(Equal(token.Token))
		Expect(issue(first, 31*time.Minute).ExpiresAt).To(BeTemporally("==", start.Add(91*time.Minute)))

		other, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		_, err = operation.Do(ctx, apple, operation.Use{Secret: inPEM(other), Now: time.Now})
		Expect(err).To(MatchError(ContainSubstring("not a key of Apple's")))
	})

	It("reads settings by the name of each kind", func() {
		read, err := kinds.All.Read(map[string]json.RawMessage{
			"apns": json.RawMessage(`{"keyId":"ABC123DEFG","teamId":"TEAM123456"}`),
			"http": json.RawMessage(`{"url":"https://api.acme.example","header":"Authorization","prefix":"Bearer "}`),
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(read).To(And(HaveLen(2), HaveKeyWithValue(policy.Issue, HaveField("KeyID", "ABC123DEFG")), HaveKeyWithValue(policy.Call, HaveField("Header", "Authorization"))))
	})

	DescribeTable("refuses settings that cannot work", func(settings, why string) {
		var given map[string]json.RawMessage
		Expect(json.Unmarshal([]byte(settings), &given)).To(Succeed())
		_, err := kinds.All.Read(given)
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("a kind that is not there", `{"reveal":{}}`, `no operation "reveal": give one of apns, github, http, oauth, sign, sign-batch`),
		Entry("a mistyped setting", `{"apns":{"keyID2":"x"}}`, "unknown field"),
		Entry("a key ID that Apple never gives", `{"apns":{"keyId":"abc","teamId":"TEAM123456"}}`, "10 capital letters"),
		Entry("an address without TLS", `{"http":{"url":"http://acme.example","header":"X"}}`, "https url"),
		Entry("two that issue", `{"apns":{"keyId":"ABC123DEFG","teamId":"TEAM123456"},"github":{"appId":"1","installationId":"2","permissions":{"contents":"read"}}}`, "second operation of kind issue"),
		Entry("one that signs a list of what another issues", `{"sign-batch":{},"apns":{"keyId":"ABC123DEFG","teamId":"TEAM123456"}}`, "do not go together"),
		Entry("one that signs what another issues", `{"sign":{},"apns":{"keyId":"ABC123DEFG","teamId":"TEAM123456"}}`, "do not go together"),
	)
})
