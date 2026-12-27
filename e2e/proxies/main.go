// Command proxies is everything around telltale's proxies for the fixtures
// beside it: servers that say which credential reached them, whoever signs the
// tokens of callers, and the connections with the real credentials.
//
// It writes what the proxy needs into a new directory, and says over HTTP where
// everything is: / is the world, and /requests is what reached the upstreams.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// realPrefix starts every real credential, so that a fixture can look for
	// one where none may be.
	realPrefix = "real-credential-"
	// anyPort is what the definitions listen on, until a free port replaces it.
	anyPort  = "127.0.0.1:18080"
	issuer   = "https://issuer.example.com"
	audience = "telltale"
)

// services are the upstreams, with the header that each takes its credential in
// and the file of its connection, whose %s are its address and credential.
var services = map[string]struct{ header, connection string }{
	"orders":    {"Authorization", "http: {url: %s, insecureTLS: true, bearer: {value: %s}}"},
	"github":    {"Authorization", "insecure_tls: true\n  github: {url: %s, personalAccessToken: {value: %s}}"},
	"anthropic": {"X-Api-Key", "insecure_tls: true\n  anthropic: {url: {value: %s}, apiKey: {value: %s}}"},
	"openai":    {"Authorization", "insecure_tls: true\n  openai: {url: {value: %s}, apiKey: {value: %s}}"},
}

// tokens are the callers who have one, and how it differs from that of coder.
var tokens = map[string]jwt.MapClaims{
	"coder":    {},
	"stranger": {"sub": "system:serviceaccount:agents:stranger"},
	"expired":  {"exp": time.Now().Add(-time.Hour).Unix()},
	"misaimed": {"aud": "another-service"},
}

// world is what the steps of a fixture need to know.
type world struct {
	// Telltale is the built program, and Dir has the files of this run.
	Telltale string `json:"telltale"`
	Dir      string `json:"dir"`
	// Listen is where the proxy of the definition is to listen, and Callers are
	// its URL with the token of each caller.
	Listen     string            `json:"listen"`
	Callers    map[string]string `json:"callers"`
	URLs       map[string]string `json:"urls"`
	Kubeconfig string            `json:"kubeconfig,omitempty"`
}

func main() {
	listen := flag.String("listen", "", "address to say where everything is")
	definition := flag.String("definition", "", "definition to give a free port")
	cluster := flag.String("cluster", "", "address of a Kubernetes API server, with its token in CLUSTER_TOKEN and the path of its log in CLUSTER_LOG")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *listen, *definition, *cluster); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, listen, definition, cluster string) (err error) {
	made := world{URLs: map[string]string{}}
	if made.Telltale, err = filepath.Abs(".bin/telltale"); err != nil {
		return err
	}
	if _, err := os.Stat(made.Telltale); err != nil {
		return fmt.Errorf("run make build first: %w", err)
	}
	if made.Dir, err = newDir(); err != nil {
		return err
	}
	if made.Listen, err = freeAddress(); err != nil {
		return err
	}
	files := writer{dir: made.Dir}
	proxyCA, proxyKey := authority("telltale proxy")
	files.pem("ca.pem", "CERTIFICATE", proxyCA.Raw)
	files.pem("ca-key.pem", "PRIVATE KEY", pkcs8(proxyKey))
	upstreamCA, upstreamKey := authority("upstream")
	files.pem("upstream-ca.pem", "CERTIFICATE", upstreamCA.Raw)
	made.Callers = files.callers(made.Listen)
	if definition != "" {
		text, err := os.ReadFile(definition)
		if err != nil {
			return err
		}
		if !strings.Contains(string(text), anyPort) {
			return fmt.Errorf("%s does not listen on %s", definition, anyPort)
		}
		files.text(filepath.Base(definition), strings.Replace(string(text), anyPort, made.Listen, 1))
	}

	served := &upstream{reached: []reached{}}
	certificate := leaf(upstreamCA, upstreamKey)
	for name, service := range services {
		listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{certificate}})
		if err != nil {
			return err
		}
		defer func() { _ = listener.Close() }()
		credential := realPrefix + name
		made.URLs[name] = fmt.Sprintf("https://localhost:%d", listener.Addr().(*net.TCPAddr).Port)
		files.connection(name, fmt.Sprintf(service.connection, made.URLs[name], credential))
		go func() { _ = http.Serve(listener, served.as(name, service.header, credential)) }()
	}
	if cluster != "" {
		if made.Kubeconfig, err = files.cluster(cluster, os.Getenv("CLUSTER_LOG"), os.Getenv("CLUSTER_TOKEN"), made.Callers["coder"]); err != nil {
			return err
		}
	}
	if files.err != nil {
		return files.err
	}
	return serve(ctx, listen, made, served)
}

// serve says where everything is, until ctx ends.
func serve(ctx context.Context, listen string, made world, served *upstream) error {
	routes := http.NewServeMux()
	routes.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { answer(w, made) })
	routes.HandleFunc("GET /requests", func(w http.ResponseWriter, _ *http.Request) {
		served.mu.Lock()
		defer served.mu.Unlock()
		answer(w, served.reached)
	})
	server := &http.Server{Addr: listen, Handler: routes, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func answer(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func newDir() (string, error) {
	parent, err := filepath.Abs(".tmp/e2e")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, "")
}

func freeAddress() (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	return listener.Addr().String(), listener.Close()
}

// upstream answers every request with what reached it, and keeps that.
type upstream struct {
	mu      sync.Mutex
	reached []reached
}

// reached is a request as an upstream saw it. Credential is what it brought: the
// real one, a placeholder, one of the client's own or none. The credential itself
// is never repeated, or it would be recorded with the answer.
type reached struct {
	Service    string            `json:"service"`
	Method     string            `json:"method"`
	Path       string            `json:"path"`
	Credential string            `json:"credential"`
	Headers    map[string]string `json:"headers"`
	Body       json.RawMessage   `json:"body,omitempty"`
}

func (u *upstream) as(name, header, credential string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := reached{Service: name, Method: r.Method, Path: r.URL.Path, Headers: map[string]string{}}
		_, token, bearer := strings.Cut(r.Header.Get(header), " ")
		if !bearer {
			token = r.Header.Get(header)
		}
		switch {
		case token == "":
			got.Credential = "none"
		case token == credential:
			got.Credential = "real"
		case strings.Contains(token, "placeholder"):
			got.Credential = "placeholder"
		default:
			got.Credential = "own"
		}
		for name := range r.Header {
			if strings.HasPrefix(name, "X-") && name != "X-Api-Key" {
				got.Headers[strings.ToLower(name)] = r.Header.Get(name)
			}
		}
		if body, err := io.ReadAll(r.Body); err == nil && json.Valid(body) {
			got.Body = body
		}
		u.mu.Lock()
		u.reached = append(u.reached, got)
		u.mu.Unlock()
		answer(w, got)
	})
}

// writer writes files into a directory, and keeps the first error.
type writer struct {
	dir string
	err error
}

func (w *writer) text(name, text string) {
	if w.err != nil {
		return
	}
	at := filepath.Join(w.dir, name)
	if w.err = os.MkdirAll(filepath.Dir(at), 0o700); w.err == nil {
		w.err = os.WriteFile(at, []byte(text), 0o600)
	}
}

func (w *writer) pem(name, kind string, der []byte) {
	w.text(name, string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})))
}

func (w *writer) connection(name, spec string) {
	w.text(".connections/"+name+".yaml", "apiVersion: mission-control.flanksource.com/v1\nkind: Connection\nmetadata: {name: "+name+"}\nspec:\n  "+spec+"\n")
}

// callers writes the key that the tokens of callers are checked with, and returns
// the URL of the proxy for each caller.
func (w *writer) callers(listen string) map[string]string {
	urls := map[string]string{"nobody": "http://" + listen}
	key := rsaKey()
	exponent := big.NewInt(int64(key.E)).Bytes()
	set, err := json.Marshal(map[string]any{"keys": []any{map[string]string{
		"kty": "RSA", "kid": "k", "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(exponent),
	}}})
	must(err)
	w.text("jwks.json", string(set))
	for name, changed := range tokens {
		claims := jwt.MapClaims{"iss": issuer, "aud": audience, "sub": "system:serviceaccount:agents:coder", "exp": time.Now().Add(time.Hour).Unix()}
		for claim, value := range changed {
			claims[claim] = value
		}
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = "k"
		signed, err := token.SignedString(key)
		must(err)
		urls[name] = "http://agent:" + signed + "@" + listen
	}
	return urls
}

func rsaKey() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(err)
	return key
}

func pkcs8(key *rsa.PrivateKey) []byte {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	must(err)
	return der
}

func authority(name string) (*x509.Certificate, *rsa.PrivateKey) {
	key := rsaKey()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	must(err)
	made, err := x509.ParseCertificate(der)
	must(err)
	return made, key
}

func leaf(ca *x509.Certificate, caKey *rsa.PrivateKey) tls.Certificate {
	key := rsaKey()
	template := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		DNSNames: []string{"localhost"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, caKey)
	must(err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// indent puts a block under a YAML key.
func indent(text, by string) string {
	var out strings.Builder
	for lines := bufio.NewScanner(strings.NewReader(text)); lines.Scan(); {
		out.WriteString(by + lines.Text() + "\n")
	}
	return out.String()
}
