package brokered

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault/hub"
)

func TestBrokered(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Workloads of a broker at an offline hub")
}

const (
	broker  = "https://access.example.com"
	address = "https://hub.example.com"
)

func key() *rsa.PrivateKey {
	made, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return made
}

var brokers, another = key(), key()

func write(path, kind string, der []byte) string {
	GinkgoHelper()
	Expect(os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600)).To(Succeed())
	return path
}

var _ = Describe("the door for a broker's workloads", func() {
	var (
		place *Place
		roots *x509.CertPool
		names func()
	)
	BeforeEach(func() {
		directory := GinkgoT().TempDir()
		signer, err := issuer.New(issuer.Options{Address: broker, Keys: []*rsa.PrivateKey{brokers}})
		Expect(err).NotTo(HaveOccurred())
		w := httptest.NewRecorder()
		signer.ServeHTTP(w, httptest.NewRequest(http.MethodGet, issuer.KeysPath, nil))
		place = &Place{Listen: "127.0.0.1:0", Certificate: filepath.Join(directory, "tls.crt"), CertificateKey: filepath.Join(directory, "tls.key"),
			Address: address, Issuer: broker, JWKS: w.Body.String()}
		names = func() {
			own := key()
			template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "hub"}, DNSNames: []string{"hub.example.com"},
				NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
			der, err := x509.CreateCertificate(rand.Reader, template, template, &own.PublicKey, own)
			Expect(err).NotTo(HaveOccurred())
			write(place.Certificate, "CERTIFICATE", der)
			private, err := x509.MarshalPKCS8PrivateKey(own)
			Expect(err).NotTo(HaveOccurred())
			write(place.CertificateKey, "PRIVATE KEY", private)
			made, err := x509.ParseCertificate(der)
			Expect(err).NotTo(HaveOccurred())
			roots = x509.NewCertPool()
			roots.AddCert(made)
		}
		names()
	})

	sign := func(key *rsa.PrivateKey, changes jwt.MapClaims) string {
		GinkgoHelper()
		claims := jwt.MapClaims{"iss": broker, "aud": address, "sub": "workload:reader:cluster/system:serviceaccount:ai:gateway", "iat": time.Now().Unix(), "exp": time.Now().Add(15 * time.Minute).Unix()}
		for name, value := range changes {
			claims[name] = value
		}
		var published struct {
			Keys []struct {
				ID string `json:"kid"`
			} `json:"keys"`
		}
		Expect(json.Unmarshal([]byte(place.JWKS), &published)).To(Succeed())
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = published.Keys[0].ID
		text, err := token.SignedString(key)
		Expect(err).NotTo(HaveOccurred())
		return text
	}
	caller := func(p *Place, headers ...string) (*identity.Caller, error) {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		for _, header := range headers {
			r.Header.Add("Authorization", header)
		}
		return (&door{tokens: tokens{config: p.config(), now: time.Now}}).Caller(r)
	}

	It("is a workload that the broker vouches for, which is never one of a tailnet", func() {
		found, err := caller(place, "Bearer "+sign(brokers, jwt.MapClaims{"login": "alice@acme.com", "groups": []string{"tag:app"}}))
		Expect(err).NotTo(HaveOccurred())
		Expect(found.ExpiresAt).To(BeTemporally("~", time.Now().Add(15*time.Minute), 2*time.Second))
		found.ExpiresAt = time.Time{}
		Expect(found).To(Equal(&identity.Caller{Provider: "broker", Subject: "workload:reader:cluster/system:serviceaccount:ai:gateway",
			Claims: jwt.MapClaims{"role": "reader", "issuer": "cluster", "subject": "system:serviceaccount:ai:gateway"}}))
	})

	DescribeTable("lets nobody else in", func(token func() []string) {
		_, err := caller(place, token()...)
		Expect(err).To(MatchError(hub.ErrToken))
	},
		Entry("without a token", func() []string { return nil }),
		Entry("with two", func() []string {
			good := "Bearer " + sign(brokers, nil)
			return []string{good, good}
		}),
		Entry("with another scheme", func() []string { return []string{"Basic " + sign(brokers, nil)} }),
		Entry("with one for another service of the same broker", func() []string {
			return []string{"Bearer " + sign(brokers, jwt.MapClaims{"aud": "https://orders.example.com"})}
		}),
		Entry("with one for a cluster of the same broker", func() []string { return []string{"Bearer " + sign(brokers, jwt.MapClaims{"aud": "telltale:staging"})} }),
		Entry("with one of another issuer", func() []string {
			return []string{"Bearer " + sign(brokers, jwt.MapClaims{"iss": "https://elsewhere.example.com"})}
		}),
		Entry("with one that somebody else signed", func() []string { return []string{"Bearer " + sign(another, nil)} }),
		Entry("with one that is over", func() []string {
			return []string{"Bearer " + sign(brokers, jwt.MapClaims{"exp": time.Now().Add(-10 * time.Minute).Unix()})}
		}),
		Entry("with a person's", func() []string {
			return []string{"Bearer " + sign(brokers, jwt.MapClaims{"sub": "role:reader:alice@acme.com"})}
		}),
		Entry("with a name of a tailnet", func() []string { return []string{"Bearer " + sign(brokers, jwt.MapClaims{"sub": "alice@acme.com"})} }),
		Entry("with one that nobody signed", func() []string {
			token, err := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{"iss": broker, "aud": address, "sub": "workload:reader:cluster/x", "exp": time.Now().Add(time.Minute).Unix()}).SignedString(jwt.UnsafeAllowNoneSignatureType)
			Expect(err).NotTo(HaveOccurred())
			return []string{"Bearer " + token}
		}),
	)

	It("does not say that a token is bad while the broker's keys cannot be read, nor ask for them each time", func() {
		now := time.Now()
		d := &door{tokens: tokens{config: place.config(), now: func() time.Time { return now }}}
		d.tokens.config.JWKS = filepath.Join(GinkgoT().TempDir(), "later")
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set("Authorization", "Bearer "+sign(brokers, nil))
		_, err := d.Caller(r)
		Expect(err).To(MatchError(hub.ErrUnavailable))
		Expect(os.WriteFile(d.tokens.config.JWKS, []byte(place.JWKS), 0o600)).To(Succeed())
		_, err = d.Caller(r)
		Expect(err).To(MatchError(hub.ErrUnavailable))
		now = now.Add(again)
		Expect(d.Caller(r)).To(HaveField("Provider", "broker"))
	})

	It("answers over TLS alone, with a certificate that can change", func(spec SpecContext) {
		ctx, stop := context.WithCancel(spec)
		doors, err := hub.Open(ctx, place)
		Expect(err).NotTo(HaveOccurred())
		ended := make(chan error, 1)
		go func() {
			ended <- hub.Serve(ctx, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, hub.Caller(r.Context()).Subject)
			}), doors...)
		}()
		defer func() {
			stop()
			Eventually(ended, "5s").Should(Receive(BeNil()))
		}()
		get := func(token string) (int, string) {
			GinkgoHelper()
			client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, DisableKeepAlives: true,
				DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, network, doors[0].Addr().String())
				}}}
			r, err := http.NewRequestWithContext(spec, http.MethodGet, address, nil)
			Expect(err).NotTo(HaveOccurred())
			r.Header.Set("Authorization", "Bearer "+token)
			response, err := client.Do(r)
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = response.Body.Close() }()
			body, err := io.ReadAll(response.Body)
			Expect(err).NotTo(HaveOccurred())
			return response.StatusCode, string(body)
		}
		status, body := get(sign(brokers, nil))
		Expect(status).To(Equal(200))
		Expect(body).To(HavePrefix("workload:reader:"))
		names()
		status, body = get(sign(another, nil))
		Expect(status).To(Equal(http.StatusUnauthorized))
		Expect(body).To(Equal("the token is not accepted\n"))

		response, err := http.Get("http://" + doors[0].Addr().String())
		Expect(err).NotTo(HaveOccurred())
		defer func() { _ = response.Body.Close() }()
		Expect(response.StatusCode).To(Equal(http.StatusBadRequest))
	})

	DescribeTable("refuses settings that cannot work", func(change func(*Place), why string) {
		change(place)
		Expect(place.Validate()).To(MatchError(ContainSubstring(why)))
	},
		Entry("no TLS", func(p *Place) { p.Certificate, p.CertificateKey = "", "" }, "must not go over plain HTTP"),
		Entry("an address without TLS", func(p *Place) { p.Address = "http://hub.example.com" }, "address must be https"),
		Entry("no address, which would be any audience", func(p *Place) { p.Address = "" }, "address must be https"),
		Entry("a broker without TLS", func(p *Place) { p.Issuer = "http://access.example.com" }, "issuer must be https"),
		Entry("the broker's own address", func(p *Place) { p.Address = p.Issuer }, "cannot be the same"),
	)
	It("takes the settings of these specs", func() { Expect(place.Validate()).To(Succeed()) })
})
