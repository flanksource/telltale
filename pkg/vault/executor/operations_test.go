package executor

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/vault/policy"
)

func TestExecutor(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Vault operations")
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
		v := &Vault{Outside: server.Client()}
		to := &policy.HTTP{URL: server.URL + "/v1/", Header: "X-Key", Prefix: "Key "}
		call := func(path string) (*Answer, error) {
			return v.call(ctx, []byte(secret+"\n"), to, map[string]any{"method": "POST", "path": path, "body": "hello"})
		}
		Expect(call("/payments?limit=1")).To(Equal(&Answer{Status: 200, Body: "ok"}))
		Expect(call("/away")).To(HaveField("Status", http.StatusFound))
		Expect(got).To(Equal([]string{"POST /v1/payments?limit=1 Key " + secret + " hello", "POST /v1/away Key " + secret + " hello"}))
		// What a rule reads has to be what is sent.
		for _, path := range []string{"https://elsewhere.example/", "//elsewhere.example/", "/../admin", "/%2e%2e/admin", "/%70ayments", "/a//b", "/./a", "/a/", "a", "/a#b", "/a?%61dmin=1"} {
			_, err := call(path)
			Expect(err).To(MatchError(ContainSubstring("below the policy's url")), path)
		}
		Expect(got).To(HaveLen(2))
		Expect(call("/q?name=a%26b%20c")).To(HaveField("Status", http.StatusOK))
		Expect(got[2]).To(ContainSubstring("/v1/q?name=a%26b%20c "))
		_, err := v.call(ctx, []byte(secret), to, map[string]any{"method": "POST", "path": "/a", "body": map[string]any{"amount": 1}})
		Expect(err).To(MatchError("body has to be a text"))

		answer = strings.Repeat("a", 1<<20)
		Expect(call("/whole")).To(HaveField("Body", HaveLen(1<<20)))
		answer += "a"
		_, err = call("/more")
		Expect(err).To(MatchError(ContainSubstring("the answer is larger than 1 MiB")))

		for _, echo := range []string{secret, base64.StdEncoding.EncodeToString([]byte(secret)), hex.EncodeToString([]byte(secret)), "s3cret%2Fwith%2Bsigns"} {
			answer = "you sent " + echo
			_, err := call("/echo")
			Expect(err).To(MatchError("the answer has the secret in it"), echo)
		}
	})

	It("signs a digest, and nothing else", func() {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		der, err := x509.MarshalPKCS8PrivateKey(key)
		Expect(err).NotTo(HaveOccurred())
		encoded := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
		digest := sha256.Sum256([]byte("a release"))
		signed, err := sign(encoded, map[string]any{"sha256": hex.EncodeToString(digest[:])})
		Expect(err).NotTo(HaveOccurred())
		Expect(ecdsa.VerifyASN1(&key.PublicKey, digest[:], signed.Signature)).To(BeTrue())
		for _, input := range []map[string]any{nil, {"sha256": "ab"}, {"sha256": 7}, {"sha256": strings.Repeat("zz", 32)}} {
			_, err := sign(encoded, input)
			Expect(err).To(HaveOccurred())
		}
		_, err = sign([]byte("not a key"), map[string]any{"sha256": hex.EncodeToString(digest[:])})
		Expect(err).To(MatchError("the secret is not a private key in PEM"))
	})
})
