package accessgateway_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flanksource/commons-db/connection/crd"
	"github.com/flanksource/commons-db/connection/plugin"
	"github.com/flanksource/commons-db/types"
	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/internal/accessgateway"
	"github.com/flanksource/telltale/internal/accessresources"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/reach"
)

// This program is also a connection plugin, when it is started as one.
func TestAccessGateway(t *testing.T) {
	if slices.Contains(os.Args, "plugin") {
		if err := plugin.Serve(context.Background(), vault{}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access gateway on Kubernetes")
}

const (
	broker  = "https://access.example.com"
	address = "https://gateway.example.com"
)

// vault is a plugin whose answers are files of the directory ACME_FILES.
type vault struct{}

func (vault) Info() plugin.Info { return plugin.Info{Type: "acme", Label: "Acme"} }
func (vault) List(context.Context, plugin.ListRequest) (plugin.ListResponse, error) {
	return plugin.ListResponse{Items: []plugin.Entry{{Ref: "connection://acme/key", Name: "key", Type: "acme"}}}, nil
}
func (v vault) Describe(ctx context.Context, reference plugin.Reference) (plugin.Entry, error) {
	if reference.Name != "key" {
		return plugin.Entry{}, plugin.Refuse(plugin.ReasonNotFound, "there is no %s", reference.Name)
	}
	listed, err := v.List(ctx, plugin.ListRequest{})
	return listed.Items[0], err
}

func note(name, text string) error {
	file, err := os.OpenFile(filepath.Join(os.Getenv("ACME_FILES"), name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = file.WriteString(text + "\n")
	return errors.Join(err, file.Close())
}

func (vault) Resolve(_ context.Context, reference plugin.Reference) (plugin.Resolved, error) {
	if err := note("asked", reference.Name); err != nil {
		return plugin.Resolved{}, err
	}
	key := types.EnvVar{ValueStatic: "vault-key"}
	lease := &plugin.Lease{ID: "lease-" + reference.Name, ExpiresAt: time.Now().Add(time.Hour)}
	switch reference.Name {
	case "key":
		return plugin.Resolved{Connection: crd.ConnectionSpec{Type: "acme", Password: key}, Lease: lease}, nil
	case "billing":
		return plugin.Resolved{Connection: crd.ConnectionSpec{HTTP: &crd.ConnectionHTTP{URL: "https://billing.example.com/api", Bearer: key}}, Lease: lease}, nil
	case "elsewhere":
		return plugin.Resolved{Connection: crd.ConnectionSpec{HTTP: &crd.ConnectionHTTP{URL: "https://other.example.com", Bearer: key}}}, nil
	case "reads-a-secret":
		return plugin.Resolved{Connection: crd.ConnectionSpec{Type: "acme", Password: types.EnvVar{ValueStatic: "secret://keys/billing"}}}, nil
	case "waits":
		return plugin.Resolved{}, &plugin.Error{Reason: plugin.ReasonApprovalRequired, Message: "vault-key waits", URL: "https://vault.example.com/approve/1"}
	case "gone":
		return plugin.Resolved{}, plugin.Refuse(plugin.ReasonUnavailable, "vault-key is away")
	case "denied":
		return plugin.Resolved{}, plugin.Refuse(plugin.ReasonDenied, "vault-key is not for you")
	}
	return plugin.Resolved{}, plugin.Refuse(plugin.ReasonNotFound, "there is no %s", reference.Name)
}

func (vault) Renew(_ context.Context, id string) (plugin.Lease, error) {
	return plugin.Lease{ID: id, ExpiresAt: time.Now().Add(time.Hour)}, nil
}
func (vault) Release(_ context.Context, id string) error { return note("released", id) }

// install puts the plugin into a directory of its own.
func install() string {
	GinkgoHelper()
	directory := GinkgoT().TempDir()
	Expect(os.WriteFile(filepath.Join(directory, "connection-acme"), []byte("#!/bin/sh\nexec '"+os.Args[0]+"' -test.run='^TestAccessGateway$' plugin\n"), 0o700)).To(Succeed())
	return directory
}

func resource(document string) *unstructured.Unstructured {
	GinkgoHelper()
	// Through its own decoder, for whole numbers.
	text, err := yaml.YAMLToJSON([]byte(document))
	Expect(err).NotTo(HaveOccurred())
	object := &unstructured.Unstructured{}
	Expect(object.UnmarshalJSON(text)).To(Succeed())
	return object
}

func connection(name, spec string) *unstructured.Unstructured {
	GinkgoHelper()
	return resource("{apiVersion: mission-control.flanksource.com/v1, kind: Connection, metadata: {name: " + name + ", namespace: ai, labels: {gateway: ai}}, spec: {" + spec + "}}")
}

// policyOf is a policy with roles of its own, made at a time that has an order.
func policyOf(name string, at int, roles ...string) *unstructured.Unstructured {
	GinkgoHelper()
	return resource(fmt.Sprintf(`
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: %s, namespace: access, generation: 1, creationTimestamp: "2030-01-0%dT00:00:00Z", labels: {team: %s}}
spec:
  principals: [{provider: google}]
  roles:
    - %s
`, name, at, name, strings.Join(roles, "\n    - ")))
}

const (
	invoices = `{name: invoices, http: {credential: billing, url: "https://billing.example.com/api", methods: [GET, POST], paths: [/v2/**]}, approval: self, maxDuration: 1h, access: [remote-proxy]}`
	orders   = `{name: orders, http: {credential: orders, url: "http://orders.shop.svc:8080", methods: [GET], paths: [/**]}, approval: self, maxDuration: 1h, access: [remote-proxy]}`
	claude   = `{name: claude, anthropic: {credential: writing, models: ["claude-*"]}, approval: self, maxDuration: 1h, access: [remote-proxy]}`

	billingSpec = `http: {url: "https://billing.example.com/api", bearer: {valueFrom: {secretKeyRef: {name: keys, key: billing}}}}`
	ordersSpec  = `http: {url: "http://orders.shop.svc:8080", bearer: {valueFrom: {secretKeyRef: {name: keys, key: orders}}}}`
	writingSpec = `anthropic: {apiKey: {valueFrom: {secretKeyRef: {name: keys, key: writing}}}}`
)

// asked is one request that a service got.
type asked struct{ url, authorization, key, body string }

// world is a gateway, its cluster and everything that it could reach.
type world struct {
	settings  map[string]string
	resources *fake.FakeDynamicClient
	cluster   *kubefake.Clientset
	signer    *issuer.Issuer
	tokens    string
	files     string
	policies  []*unstructured.Unstructured

	mu      sync.Mutex
	got     []asked
	answers map[string]http.HandlerFunc
	log     bytes.Buffer
	tls     []reach.TLS

	// later is how far the clock of kept credentials is ahead.
	later  atomic.Int64
	server *accessgateway.Server
	client func(reach.TLS) (http.RoundTripper, error)
}

func newWorld() *world {
	GinkgoHelper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	Expect(err).NotTo(HaveOccurred())
	w := &world{tokens: GinkgoT().TempDir(), files: GinkgoT().TempDir(), answers: map[string]http.HandlerFunc{}}
	w.signer, err = issuer.New(issuer.Options{Address: broker, Keys: []*rsa.PrivateKey{key}, TokenEndpoint: broker + "/token"})
	Expect(err).NotTo(HaveOccurred())
	w.answers["access.example.com"] = w.signer.ServeHTTP
	w.settings = map[string]string{"GATEWAY": address, "BROKER": broker, "POLICIES_NAMESPACE": "access", "NAMESPACE": "ai", "NAME": "ai",
		"CONNECTIONS": `[{"matchLabels":{"gateway":"ai"}}]`, "CONNECTION_PLUGINS_DIR": install()}
	GinkgoT().Setenv("ACME_FILES", w.files)
	w.cluster = kubefake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "keys", Namespace: "ai"},
		Data: map[string][]byte{"billing": []byte("billing-key"), "orders": []byte("orders-key"), "writing": []byte("writing-key")}})
	DeferCleanup(func() {
		if CurrentSpecReport().Failed() {
			GinkgoWriter.Println("the gateway's log:\n" + w.logged())
		}
	})
	w.client = func(settings reach.TLS) (http.RoundTripper, error) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.tls = append(w.tls, settings)
		return w, nil
	}
	return w
}

// RoundTrip is the network.
func (w *world) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	w.mu.Lock()
	answer := w.answers[r.URL.Hostname()]
	if r.URL.Hostname() != "access.example.com" {
		w.got = append(w.got, asked{r.URL.String(), r.Header.Get("Authorization"), r.Header.Get("X-Api-Key"), string(body)})
	}
	w.mu.Unlock()
	r = r.Clone(r.Context())
	r.Body = io.NopCloser(bytes.NewReader(body))
	recorder := httptest.NewRecorder()
	if answer != nil {
		answer(recorder, r)
	} else {
		_, _ = recorder.WriteString(`{"ok":true}`)
	}
	return recorder.Result(), nil
}

func (w *world) requests() []asked {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.got)
}

func (w *world) answer(host string, with http.HandlerFunc) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.answers[host] = with
}

func (w *world) logged() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.log.String()
}

// read counts how often a Secret was read.
func (w *world) read() int {
	count := 0
	for _, action := range w.cluster.Actions() {
		if action.GetVerb() == "get" && action.GetResource().Resource == "secrets" {
			count++
		}
	}
	return count
}

func (w *world) options(objects ...*unstructured.Unstructured) accessgateway.Options {
	GinkgoHelper()
	var listed []runtime.Object
	for _, object := range objects {
		listed = append(listed, object)
	}
	w.resources = fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		accessresources.AccessPolicies: "AccessPolicyList", accessresources.Connections: "ConnectionList", accessgateway.AccessGateways: "AccessGatewayList",
	}, listed...)
	// The fake would guess another plural for it.
	_, err := w.resources.Resource(accessgateway.AccessGateways).Namespace("ai").Create(context.Background(), resource("{apiVersion: telltale.flanksource.com/v1alpha1, kind: AccessGateway, metadata: {name: ai, namespace: ai, generation: 3}, status: {conditions: [{type: Ready}]}}"), metav1.CreateOptions{})
	Expect(err).NotTo(HaveOccurred())
	return accessgateway.Options{
		Setting: func(name string) string { return w.settings[name] }, Resources: w.resources, Kubernetes: w.cluster, Config: &rest.Config{Host: "https://10.0.0.1"},
		Client: func(settings reach.TLS) (http.RoundTripper, error) { return w.client(settings) }, Tokens: w.tokens,
		Log: func(entry any) {
			w.mu.Lock()
			defer w.mu.Unlock()
			_ = json.NewEncoder(&w.log).Encode(entry)
		},
		Now: func() time.Time { return time.Now().Add(time.Duration(w.later.Load())) },
	}
}

// start runs a gateway until the spec is over.
func (w *world) start(objects ...*unstructured.Unstructured) *world {
	GinkgoHelper()
	for _, object := range objects {
		if object.GetKind() == access.Kind {
			w.policies = append(w.policies, object)
		}
	}
	server, err := accessgateway.New(w.options(objects...))
	Expect(err).NotTo(HaveOccurred())
	w.server = server
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Run(ctx) }()
	DeferCleanup(func() {
		stop()
		<-done
		Expect(server.Close(context.Background())).To(Succeed())
	})
	Eventually(func() int { return w.do("GET", "/health", "", "").Code }).Should(Equal(200))
	return w
}

func (w *world) do(method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, address+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	w.server.ServeHTTP(recorder, r)
	return recorder
}

// pass is what the broker gives for a role that its policies have.
func (w *world) pass(name string) string {
	GinkgoHelper()
	return w.passFor(address, name)
}

func (w *world) passFor(gateway, name string) string {
	GinkgoHelper()
	at, err := access.NewGateway(w.signer, gateway)
	Expect(err).NotTo(HaveOccurred())
	for _, object := range w.policies {
		one, err := accessresources.Decode(object, access.Decode)
		Expect(err).NotTo(HaveOccurred())
		for i := range one.Spec.Roles {
			role := &one.Spec.Roles[i]
			if role.Name != name {
				continue
			}
			rules, err := one.RulesDigest(role)
			Expect(err).NotTo(HaveOccurred())
			made, err := access.Issuers{Gateway: at}.Issue(context.Background(), access.Wanted{Role: role, Rules: rules, Access: credential.RemoteProxy,
				Holder: &identity.Caller{Provider: "google", Subject: "1", Claims: jwt.MapClaims{"email": "ada@example.com"}}, Until: time.Now().Add(15 * time.Minute)})
			Expect(err).NotTo(HaveOccurred())
			session, err := credential.Read[credential.Session](*made)
			Expect(err).NotTo(HaveOccurred())
			return session.Token
		}
	}
	Fail("no policy has the role " + name)
	return ""
}

func (w *world) get(role string) *httptest.ResponseRecorder {
	GinkgoHelper()
	path := map[string]string{"invoices": "/v2/invoices", "orders": "/list"}[role]
	return w.do("GET", "/"+role+path, w.pass(role), "")
}

// serving is the status that the gateway has written.
func (w *world) serving() map[string]any {
	object, err := w.resources.Resource(accessgateway.AccessGateways).Namespace("ai").Get(context.Background(), "ai", metav1.GetOptions{})
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	serving, _, _ := unstructured.NestedMap(object.Object, "status", "serving")
	return serving
}

// reason is why a role is not ready, "ready", or "none" where it is not there.
func (w *world) reason(role string) func() string {
	return func() string {
		roles, _, _ := unstructured.NestedSlice(w.serving(), "roles")
		for _, one := range roles {
			if found := one.(map[string]any); found["name"] == role {
				if found["ready"] == true {
					return "ready"
				}
				return found["reason"].(string)
			}
		}
		return "none"
	}
}

func (w *world) file(name string) []string {
	text, err := os.ReadFile(filepath.Join(w.files, name))
	if err != nil {
		return nil
	}
	return strings.Fields(string(text))
}

// listen serves on this machine alone.
func listen() net.Listener {
	GinkgoHelper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	return listener
}

// key changes one of the Secret keys.
func (w *world) key(name, value string) {
	GinkgoHelper()
	secret, err := w.cluster.CoreV1().Secrets("ai").Get(context.Background(), "keys", metav1.GetOptions{})
	Expect(err).NotTo(HaveOccurred())
	secret = secret.DeepCopy()
	secret.Data[name] = []byte(value)
	_, err = w.cluster.CoreV1().Secrets("ai").Update(context.Background(), secret, metav1.UpdateOptions{})
	Expect(err).NotTo(HaveOccurred())
}

func (w *world) secret(name, key, value string) {
	GinkgoHelper()
	_, err := w.cluster.CoreV1().Secrets("ai").Create(context.Background(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ai"}, Data: map[string][]byte{key: []byte(value)}}, metav1.CreateOptions{})
	Expect(err).NotTo(HaveOccurred())
}
