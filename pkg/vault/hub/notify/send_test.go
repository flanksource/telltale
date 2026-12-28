package notify_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/hub/notify"
)

func TestNotify(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Notifications of a hub")
}

func must[T any](value T, err error) T {
	GinkgoHelper()
	Expect(err).NotTo(HaveOccurred())
	return value
}

var _ = Describe("a push through Apple", func() {
	address := strings.Repeat("ab", 32)
	var (
		file   notify.KeyFile
		status int
		tokens map[string]bool
		body   map[string]any
		apns   *notify.APNs
	)
	BeforeEach(func() {
		key := must(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
		file = notify.KeyFile{File: filepath.Join(GinkgoT().TempDir(), "key.p8"), KeyID: "KEY", TeamID: "TEAM"}
		Expect(os.WriteFile(file.File, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(key))}), 0o600)).To(Succeed())
		status, tokens, body = http.StatusOK, map[string]bool{}, nil
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw := strings.TrimPrefix(r.Header.Get("Authorization"), "bearer ")
			parsed, err := jwt.Parse(raw, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }, jwt.WithIssuer("TEAM"), jwt.WithIssuedAt(), jwt.WithValidMethods([]string{"ES256"}))
			if err != nil || parsed.Header["kid"] != "KEY" || r.ProtoMajor != 2 || r.URL.Path != "/3/device/"+address || r.Header.Get("apns-topic") != "com.example.vault" || r.Header.Get("apns-push-type") != "alert" {
				http.Error(w, "that is not how Apple wants it", http.StatusBadRequest)
				return
			}
			tokens[raw] = true
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.WriteHeader(status)
		}))
		server.EnableHTTP2 = true
		server.StartTLS()
		DeferCleanup(server.Close)
		apns = &notify.APNs{Client: server.Client(), URL: server.URL, Topic: "com.example.vault", Tokens: file}
	})
	send := func(ctx context.Context) error {
		return apns.Send(ctx, address, notify.Event{Kind: notify.Approve, ID: "request-1", To: []string{"acme/alice-iphone"}})
	}

	It("says what happened and its ID, names nobody, and uses one token for many", func(ctx SpecContext) {
		Expect(send(ctx)).To(Succeed())
		Expect(send(ctx)).To(Succeed())
		Expect(tokens).To(HaveLen(1))
		Expect(body).To(Equal(map[string]any{"aps": map[string]any{"alert": map[string]any{"title": "Telltale vault", "body": notify.Texts[notify.Approve]}, "sound": "default"}, "event": "approve", "id": "request-1"}))
	})

	It("knows when an app is gone, and when it should try again", func(ctx SpecContext) {
		status = http.StatusGone
		Expect(send(ctx)).To(MatchError(notify.ErrGone))
		status = http.StatusServiceUnavailable
		Expect(send(ctx)).To(And(MatchError(ContainSubstring("status 503")), Not(MatchError(notify.ErrGone))))
	})

	It("has a key that signs for nothing else", func(ctx SpecContext) {
		for _, r := range []keeper.TokenRequest{{Audience: "https://example.com"}, {Audience: notify.Audience, Subject: "me"}, {Audience: notify.Audience, Claims: map[string]any{"admin": true}}} {
			_, err := file.Issue(ctx, r)
			Expect(err).To(MatchError(ContainSubstring("only tokens for Apple's push service")))
		}
	})
})
