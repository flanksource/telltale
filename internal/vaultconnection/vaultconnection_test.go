package vaultconnection

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/commons-db/connection/plugin"
	"github.com/flanksource/commons-db/connection/plugin/plugintest"

	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
	"github.com/flanksource/telltale/pkg/vault/hub"
	"github.com/flanksource/telltale/pkg/vault/hub/brokered"
	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
)

func TestVaultConnection(t *testing.T) {
	if slices.Contains(os.Args, "plugin") {
		provider, err := FromEnv(os.Getenv)
		if err == nil {
			err = plugin.Serve(context.Background(), provider)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	RegisterFailHandler(Fail)
	RunSpecs(t, "Connections of a vault")
}

const (
	brokerAddress = "https://access.example.com"
	hubAddress    = "https://hub.example.com"
	// Whoever has the role reads the names that this spec uses, but for the closed ones.
	rules = `
@id("admin") permit (principal is Workload, action == Action::"put", resource);
@id("read") permit (principal is BrokerWorkload, action in [Action::"list", Action::"get", Action::"issue"], resource) when { principal.role == "app" };
@id("closed") forbid (principal is BrokerWorkload, action == Action::"get", resource == Secret::"closed");`
)

var _ = Describe("connection://telltale-vault", func() {
	var (
		ctx       context.Context
		directory string
		settings  map[string]string
		// broker answers an exchange. It counts them, and signs for the hub.
		exchanges atomic.Int32
		answer    func(w http.ResponseWriter, r *http.Request)
		token     func(lasts time.Duration, audience string) string
		// hubSays answers in place of the hub, if it is there.
		hubSays http.HandlerFunc
		service *secrets.Service
	)
	write := func(name string, text []byte) string {
		GinkgoHelper()
		path := filepath.Join(directory, name)
		Expect(os.WriteFile(path, text, 0o600)).To(Succeed())
		return path
	}
	put := func(name string, value []byte) {
		GinkgoHelper()
		_, err := service.Do(ctx, &identity.Caller{Provider: "tailnet", Subject: "alice@acme.com", Claims: jwt.MapClaims{"groups": []any{}}}, secrets.Put, secrets.Ask{Name: name, Value: value})
		Expect(err).NotTo(HaveOccurred())
	}
	provider := func() *Provider {
		GinkgoHelper()
		p, err := FromEnv(func(name string) string { return settings[name] })
		Expect(err).NotTo(HaveOccurred())
		return p
	}
	reference := func(path string) plugin.Reference {
		GinkgoHelper()
		parsed, ok := plugin.ParseReference("connection://telltale-vault/" + path)
		Expect(ok).To(BeTrue())
		return parsed
	}
	give := func(w http.ResponseWriter, access string, seconds int64) {
		oauth.WriteTokens(w, oauth.Tokens{Access: access, Issued: oauth.TokenTypeAccessToken, Type: oauth.Bearer, Seconds: seconds})
	}

	BeforeEach(func() {
		ctx, directory, hubSays = context.Background(), GinkgoT().TempDir(), nil
		exchanges.Store(0)
		private, err := rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		signer, err := issuer.New(issuer.Options{Address: brokerAddress, Keys: []*rsa.PrivateKey{private}})
		Expect(err).NotTo(HaveOccurred())
		token = func(lasts time.Duration, audience string) string {
			made, err := signer.Sign(issuer.Token{Subject: "workload:app:cluster/system:serviceaccount:ai:gateway", Audience: audience, Until: time.Now().Add(lasts)})
			if err != nil {
				panic(err)
			}
			return made
		}
		answer = func(w http.ResponseWriter, _ *http.Request) { give(w, token(15*time.Minute, hubAddress), 900) }
		access := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			exchanges.Add(1)
			_ = r.ParseForm()
			answer(w, r)
		}))
		DeferCleanup(access.Close)

		// The hub is the real one, with the certificate that httptest has for 127.0.0.1.
		key := make([]byte, 32)
		_, _ = rand.Read(key)
		kept := &secrets.Settings{File: filepath.Join(directory, "secrets"), Log: filepath.Join(directory, "log"), Rules: write("rules", []byte(rules)),
			Key:        json.RawMessage(`{"insecure":{"file":"` + write("key", []byte(base64.URLEncoding.EncodeToString(key))) + `"}}`),
			Operations: map[string]map[string]json.RawMessage{"telltale/apns": {"apns": json.RawMessage(`{"keyId":"ABC123DEFG","teamId":"TEAM123456"}`)}}}
		service, err = kept.Open(ctx)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(service.Close)
		Expect(service.ForBroker()).To(Succeed())
		keys := httptest.NewRecorder()
		signer.ServeHTTP(keys, httptest.NewRequest(http.MethodGet, issuer.KeysPath, nil))
		private8, err := x509.MarshalPKCS8PrivateKey(access.TLS.Certificates[0].PrivateKey)
		Expect(err).NotTo(HaveOccurred())
		serving, stop := context.WithCancel(ctx)
		doors, err := hub.Open(serving, &brokered.Place{Listen: "127.0.0.1:0", Address: hubAddress, Issuer: brokerAddress, JWKS: keys.Body.String(),
			Certificate:    write("tls.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: access.Certificate().Raw})),
			CertificateKey: write("tls.key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private8}))})
		Expect(err).NotTo(HaveOccurred())
		ended := make(chan error, 1)
		go func() {
			ended <- hub.Serve(serving, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hubSays != nil {
					hubSays(w, r)
					return
				}
				service.ServeHTTP(w, r)
			}), doors...)
		}()
		DeferCleanup(func() {
			stop()
			Eventually(ended, "10s").Should(Receive(BeNil()))
		})

		settings = map[string]string{
			EnvHub: "https://" + doors[0].Addr().String(), EnvBroker: access.URL, EnvRole: "app", EnvTokenFile: write("token", []byte("the.pod.token\n")),
			EnvCA:     write("ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: access.Certificate().Raw})),
			EnvTokens: `{"push":{"secret":"telltale/apns"}}`,
		}
		put("acme/database", []byte("correct horse\n"))
		put("plain", []byte("one"))
		apple, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		Expect(err).NotTo(HaveOccurred())
		der, err := x509.MarshalPKCS8PrivateKey(apple)
		Expect(err).NotTo(HaveOccurred())
		put("telltale/apns", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	})

	It("keeps the protocol of commons-db as a program, with the settings as variables", func() {
		for name, value := range settings {
			GinkgoT().Setenv(name, value)
		}
		path := filepath.Join(directory, "connection-telltale-vault")
		Expect(os.WriteFile(path, []byte("#!/bin/sh\nexec '"+os.Args[0]+"' -test.run='^TestVaultConnection$' plugin\n"), 0o700)).To(Succeed())
		binaries := plugin.Discover(plugin.SearchPath{Dirs: directory})
		Expect(binaries).To(HaveLen(1))
		Expect(plugintest.Check(ctx, plugintest.Options{Binary: binaries[0], Secrets: []string{"correct horse", "the.pod.token"},
			Resolve: []string{"connection://telltale-vault/plain", "connection://telltale-vault/acme%2Fdatabase", "connection://telltale-vault/push"}})).To(Succeed())

		registry := plugin.Open(plugin.Options{Host: "test", Binaries: binaries})
		defer func() { Expect(registry.Close(ctx)).To(Succeed()) }()
		value, err := registry.Resolve(ctx, reference("acme/database"))
		Expect(err).NotTo(HaveOccurred())
		Expect([]any{value.Type, value.Password, value.ExpiresAt}).To(Equal([]any{"telltale-vault", "correct horse\n", (*time.Time)(nil)}))
		made, err := registry.Resolve(ctx, reference("push"))
		Expect(err).NotTo(HaveOccurred())
		Expect(made.Password).To(HavePrefix("eyJ"))
		Expect(*made.ExpiresAt).To(BeTemporally(">", time.Now().Add(10*time.Minute)))
		_, err = registry.Resolve(ctx, reference("closed"))
		Expect(plugin.ReasonOf(err)).To(Equal(plugin.ReasonDenied))
		_, _, err = registry.Request(ctx, plugin.CredentialRequest{Ref: "connection://telltale-vault/push", TTLSeconds: 60})
		Expect(plugin.ReasonOf(err)).To(Equal(plugin.ReasonUnsupported))
	})

	It("lists what the hub shows, and each token of the settings", func() {
		listed, err := provider().List(ctx, plugin.ListRequest{})
		Expect(err).NotTo(HaveOccurred())
		Expect(listed.Items).To(HaveExactElements(
			And(HaveField("Name", "push"), HaveField("Label", "push (a token of telltale/apns)")),
			And(HaveField("Ref", "connection://telltale-vault/acme%2Fdatabase"), HaveField("Label", "acme/database"), HaveField("UpdatedAt", Not(BeZero()))),
			HaveField("Name", "plain"), HaveField("Label", "telltale/apns")))
		Expect(provider().List(ctx, plugin.ListRequest{Text: "acme/"})).To(HaveField("Items", HaveLen(1)))
	})

	It("asks the broker for the role with the token of now, once for all until shortly before it ends", func() {
		var forms []string
		signs := answer
		answer = func(w http.ResponseWriter, r *http.Request) {
			forms = append(forms, r.Method+" "+r.URL.Path+" "+r.PostForm.Encode())
			signs(w, r)
		}
		p := provider()
		now := time.Now()
		clock := &exchange{}
		*clock = exchange{endpoint: settings[EnvBroker] + "/token", role: "app", file: settings[EnvTokenFile]}
		transport, err := trusting(settings[EnvCA])
		Expect(err).NotTo(HaveOccurred())
		clock = newExchange(*clock, transport)
		clock.now = func() time.Time { return now }

		var all sync.WaitGroup
		for range 8 {
			all.Go(func() {
				defer GinkgoRecover()
				Expect(p.Resolve(ctx, reference("plain"))).To(HaveField("Connection.Password.ValueStatic", "one"))
			})
		}
		all.Wait()
		Expect(exchanges.Load()).To(BeEquivalentTo(1))

		write("token", []byte("the.next.token"))
		first, err := clock.token(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		now = now.Add(14*time.Minute - time.Second)
		Expect(clock.token(ctx, "")).To(Equal(first))
		Expect(exchanges.Load()).To(BeEquivalentTo(2))
		now = now.Add(time.Second)
		Expect(clock.token(ctx, "")).NotTo(BeEmpty())
		Expect(exchanges.Load()).To(BeEquivalentTo(3))
		form := "&grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Atoken-exchange&subject_token="
		Expect(forms).To(Equal([]string{
			"POST /token audience=role%3Aapp" + form + "the.pod.token&subject_token_type=urn%3Aietf%3Aparams%3Aoauth%3Atoken-type%3Ajwt",
			"POST /token audience=role%3Aapp" + form + "the.next.token&subject_token_type=urn%3Aietf%3Aparams%3Aoauth%3Atoken-type%3Ajwt",
			"POST /token audience=role%3Aapp" + form + "the.next.token&subject_token_type=urn%3Aietf%3Aparams%3Aoauth%3Atoken-type%3Ajwt",
		}))
	})

	It("gets another token once where the hub refuses the one it has, and no more", func() {
		for _, audience := range []string{hubAddress, "https://orders.example.com"} {
			exchanges.Store(0)
			made := []string{token(15*time.Minute, "https://orders.example.com"), token(15*time.Minute, audience)}
			answer = func(w http.ResponseWriter, _ *http.Request) { give(w, made[exchanges.Load()-1], 900) }
			_, err := provider().Resolve(ctx, reference("plain"))
			if audience == hubAddress {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(plugin.ReasonOf(err)).To(Equal(plugin.ReasonDenied))
			}
			Expect(exchanges.Load()).To(BeEquivalentTo(2))
		}
	})

	DescribeTable("says why there is no credential, without any token", func(change func(), path string, reason plugin.Reason, why string) {
		change()
		_, err := provider().Resolve(ctx, reference(path))
		Expect(plugin.ReasonOf(err)).To(Equal(reason), "%v", err)
		Expect(err).To(MatchError(And(ContainSubstring(why), Not(ContainSubstring("the.pod.token")), Not(ContainSubstring("eyJ")))))
	},
		Entry("that the rules refuse", func() {}, "closed", plugin.ReasonDenied, "no rule permits it"),
		Entry("that is not there", func() {}, "missing", plugin.ReasonNotFound, "missing"),
		Entry("whose name cannot be", func() {}, "a%zz", plugin.ReasonNotFound, "is not the name"),
		Entry("that the broker refuses", func() {
			answer = func(w http.ResponseWriter, _ *http.Request) {
				oauth.WriteError(w, http.StatusBadRequest, "invalid_target", "refused: role app is not offered to them")
			}
		}, "plain", plugin.ReasonDenied, "is not offered to them (invalid_target)"),
		Entry("while the broker cannot tell", func() {
			answer = func(w http.ResponseWriter, _ *http.Request) {
				oauth.WriteError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "try again")
			}
		}, "plain", plugin.ReasonUnavailable, "try again"),
		Entry("that the broker does not say the end of", func() { answer = func(w http.ResponseWriter, _ *http.Request) { give(w, "x", 0) } }, "plain", plugin.ReasonUnavailable, "says when it ends"),
		Entry("while the workload has no token", func() { Expect(os.Remove(settings[EnvTokenFile])).To(Succeed()) }, "plain", plugin.ReasonUnavailable, "the token of this workload"),
		Entry("while the hub is away", func() {
			hubSays = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }
		}, "plain", plugin.ReasonUnavailable, "status 502"),
		Entry("that is empty", func() { put("odd", []byte(" \n")) }, "odd", plugin.ReasonUnsupported, "is empty"),
		Entry("that is not text", func() { put("odd", []byte{0xff, 0xfe}) }, "odd", plugin.ReasonUnsupported, "is not text"),
		Entry("that would have the host read a secret of its own", func() { put("odd", []byte(" secret://default/admin/password")) }, "odd", plugin.ReasonUnsupported, "reference to another secret"),
		Entry("that would have the host open another connection", func() { put("odd", []byte("connection://default/admin")) }, "odd", plugin.ReasonUnsupported, "reference to another secret"),
	)

	It("sends no token to a broker whose certificate it does not trust", func() {
		reached := false
		answer = func(http.ResponseWriter, *http.Request) { reached = true }
		delete(settings, EnvCA)
		_, err := provider().Resolve(ctx, reference("plain"))
		Expect(plugin.ReasonOf(err)).To(Equal(plugin.ReasonUnavailable))
		Expect(err).To(MatchError(ContainSubstring("certificate")))
		Expect(reached).To(BeFalse())
	})

	DescribeTable("refuses settings that cannot work", func(change map[string]string, why string) {
		for name, value := range change {
			settings[name] = value
		}
		_, err := FromEnv(func(name string) string { return settings[name] })
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("no hub", map[string]string{EnvHub: ""}, "TELLTALE_VAULT_HUB is not set"),
		Entry("a token over plain HTTP", map[string]string{EnvHub: "http://telltale-offline"}, "must not go over plain HTTP"),
		Entry("a broker over plain HTTP", map[string]string{EnvBroker: "http://access.example.com"}, "must be https"),
		Entry("half a broker", map[string]string{EnvRole: ""}, "go together"),
		Entry("a hub with TLS and no broker", map[string]string{EnvBroker: "", EnvRole: "", EnvTokenFile: "", EnvCA: ""}, "needs the token of a broker"),
		Entry("authorities for nothing", map[string]string{EnvHub: "http://telltale-offline", EnvBroker: "", EnvRole: "", EnvTokenFile: ""}, "has no TLS"),
		Entry("a token without a secret", map[string]string{EnvTokens: `{"a":{}}`}, "needs a secret"),
		Entry("a token with a field that is not there", map[string]string{EnvTokens: `{"a":{"secret":"b","ttl":1}}`}, "must be JSON such as"),
	)

	It("needs no broker on a tailnet", func() {
		_, err := FromEnv(func(name string) string { return map[string]string{EnvHub: "http://telltale-offline"}[name] })
		Expect(err).NotTo(HaveOccurred())
	})
})
