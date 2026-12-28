package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/secret/keeper"

	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
	"github.com/flanksource/telltale/pkg/vault/operation"
)

func TestClient(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Client of an offline hub")
}

var _ = Describe("a program that uses an offline hub", func() {
	ctx := context.Background()
	var (
		answer func(action string, ask secrets.Ask) (int, any)
		asked  atomic.Int32
		h      *Hub
	)
	BeforeEach(func() {
		asked.Store(0)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked.Add(1)
			var ask secrets.Ask
			_ = json.NewDecoder(r.Body).Decode(&ask)
			if r.Header.Get(secrets.Header) != secrets.HeaderValue {
				w.WriteHeader(http.StatusTeapot)
				return
			}
			status, given := answer(r.URL.Path[len(secrets.Path):], ask)
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(given)
		}))
		DeferCleanup(server.Close)
		var err error
		h, err = New(Options{Address: server.URL})
		Expect(err).NotTo(HaveOccurred())
	})

	It("uses a token of Apple until it is nearly over, also while the hub is away", func() {
		start := time.Now()
		at, away, made := start, false, 0
		answer = func(action string, ask secrets.Ask) (int, any) {
			Expect(action + " " + ask.Name).To(Equal("issue telltale/apns"))
			if away {
				return http.StatusBadGateway, nil
			}
			made++
			return http.StatusOK, operation.Token{Token: []string{"", "first", "second", "third"}[made], ExpiresAt: at.Add(time.Hour)}
		}
		apple := &Apple{Hub: h, Secret: "telltale/apns", Now: func() time.Time { return at }}
		issue := func(after time.Duration) (string, error) {
			at = start.Add(after)
			token, err := apple.Issue(ctx, keeper.TokenRequest{Audience: AppleAudience})
			if err != nil {
				return "", err
			}
			return token.Value, nil
		}
		Expect(issue(0)).To(Equal("first"))
		Expect(issue(39 * time.Minute)).To(Equal("first"))
		Expect(asked.Load()).To(BeEquivalentTo(1))
		away = true
		Expect(issue(41 * time.Minute)).To(Equal("first"))
		Expect(issue(41*time.Minute + time.Second)).To(Equal("first"))
		Expect(asked.Load()).To(BeEquivalentTo(2), "it does not ask each time while the hub is away")
		_, err := issue(61 * time.Minute)
		Expect(err).To(MatchError(ContainSubstring("status 502")))
		away = false
		Expect(issue(62 * time.Minute)).To(Equal("second"))

		_, err = apple.Issue(ctx, keeper.TokenRequest{Audience: "https://elsewhere.example"})
		Expect(err).To(HaveOccurred())
		_, err = apple.Issue(ctx, keeper.TokenRequest{Audience: AppleAudience, Lifetime: time.Minute})
		Expect(err).To(MatchError(ContainSubstring("may last 1m0s")))
	})

	It("takes a token for an hour from a hub whose clock is a little ahead", func() {
		ahead := 30 * time.Second
		answer = func(string, secrets.Ask) (int, any) {
			return http.StatusOK, operation.Token{Token: "x", ExpiresAt: time.Now().Add(time.Hour + ahead)}
		}
		for range 2 {
			for _, issuer := range []keeper.TokenIssuer{&Apple{Hub: h, Secret: "telltale/apns"}, &GitHub{Hub: h, Secret: "acme/github"}} {
				token, err := issuer.Issue(ctx, keeper.TokenRequest{Audience: AppleAudience, Lifetime: time.Hour})
				if ahead < time.Minute {
					Expect(err).NotTo(HaveOccurred())
					Expect(token.Value).To(Equal("x"))
				} else {
					Expect(err).To(MatchError(ContainSubstring("may last 1h0m0s")))
					Expect(token).To(BeNil())
				}
			}
			ahead = 5 * time.Minute
		}
	})

	It("asks for a token of GitHub for one repository", func() {
		answer = func(_ string, ask secrets.Ask) (int, any) {
			Expect(ask.Input).To(Equal(map[string]any{"repository": "deploy"}))
			return http.StatusOK, operation.Token{Token: "ghs_x", ExpiresAt: time.Now().Add(time.Hour)}
		}
		Expect((&GitHub{Hub: h, Secret: "acme/github"}).Issue(ctx, keeper.TokenRequest{Audience: "deploy"})).To(HaveField("Value", "ghs_x"))
	})

	It("keeps the last value while the hub is away, and tells of another", func() {
		var version atomic.Int32
		version.Store(1)
		answer = func(_ string, ask secrets.Ask) (int, any) {
			switch now := int(version.Load()); now {
			case 0:
				return http.StatusBadGateway, nil
			case ask.Have:
				return http.StatusOK, secrets.Value{Version: now}
			default:
				return http.StatusOK, secrets.Value{Version: now, Value: []byte{'v', byte('0' + now)}}
			}
		}
		value := &Value{Hub: h, Secret: "acme/database"}
		Expect(value.Load(ctx)).To(BeTrue())
		Expect(value.Load(ctx)).To(BeFalse())
		Expect(value.Get()).To(Equal([]byte("v1")))

		following, stop := context.WithCancel(ctx)
		defer stop()
		said := make(chan string, 100)
		go value.Follow(following, 5*time.Millisecond, func(changed bool, err error) {
			if err != nil {
				said <- "away"
			} else if changed {
				said <- "changed"
			}
		})
		version.Store(0)
		Eventually(said).Should(Receive(Equal("away")))
		Expect(value.Get()).To(Equal([]byte("v1")))
		version.Store(2)
		Eventually(said).Should(Receive(Equal("changed")))
		Expect(value.Get()).To(Equal([]byte("v2")))
	})

	It("says when the hub refuses", func() {
		answer = func(string, secrets.Ask) (int, any) { return http.StatusForbidden, nil }
		Expect(h.Do(ctx, secrets.Get, secrets.Ask{Name: "a"}, nil)).To(MatchError(secrets.ErrRefused))
		answer = func(string, secrets.Ask) (int, any) { return http.StatusNotFound, nil }
		Expect(h.Do(ctx, secrets.Get, secrets.Ask{Name: "a"}, nil)).To(MatchError(secrets.ErrNotFound))
	})

	It("brings the token of a broker over TLS alone, and another once where the hub does not take it", func() {
		var brought []string
		good := "second"
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			brought = append(brought, r.Header.Get("Authorization"))
			if brought[len(brought)-1] != "Bearer "+good {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var ask secrets.Ask
			_ = json.NewDecoder(r.Body).Decode(&ask)
			_ = json.NewEncoder(w).Encode(secrets.Changed{Version: ask.Version})
		}))
		defer server.Close()
		token := func(_ context.Context, refused string) (string, error) {
			return map[string]string{"": "first", "first": "second"}[refused], nil
		}
		h, err := New(Options{Address: server.URL, Through: server.Client(), Token: token})
		Expect(err).NotTo(HaveOccurred())
		var changed secrets.Changed
		Expect(h.Do(ctx, secrets.Activate, secrets.Ask{Name: "a", Version: 3}, &changed)).To(Succeed())
		Expect(changed.Version).To(Equal(3))
		good = "none"
		Expect(h.Do(ctx, secrets.Get, secrets.Ask{Name: "a"}, nil)).To(MatchError(ErrToken))
		Expect(brought).To(Equal([]string{"Bearer first", "Bearer second", "Bearer first", "Bearer second"}))

		// Nobody vouches for this certificate.
		h, err = New(Options{Address: server.URL, Token: token})
		Expect(err).NotTo(HaveOccurred())
		Expect(h.Do(ctx, secrets.Get, secrets.Ask{Name: "a"}, nil)).To(MatchError(ContainSubstring("certificate")))
		Expect(brought).To(HaveLen(4))

		for _, address := range []string{"http://127.0.0.1:1", "http://telltale-offline"} {
			_, err := New(Options{Address: address, Token: token})
			Expect(err).To(MatchError(ContainSubstring("must not go over plain HTTP")))
		}
	})

	It("sends nothing to an address that is not on a tailnet", func() {
		for address, allowed := range map[string]bool{
			"100.100.1.2:80": true, "[fd7a:115c:a1e0::1]:80": true, "127.0.0.1:80": true, "[::ffff:100.64.0.1]:80": true,
			"100.128.0.1:80": false, "192.168.1.2:80": false, "93.184.215.14:80": false, "[2606:2800::1]:80": false,
		} {
			Expect(private("tcp", address, nil) == nil).To(Equal(allowed), address)
		}
		for _, address := range []string{"https://telltale-offline", "telltale-offline", "http://a:b@telltale-offline", "http://telltale-offline/x"} {
			_, err := New(Options{Address: address})
			Expect(err).To(HaveOccurred(), address)
		}
	})
})
