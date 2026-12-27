package accessserver_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/internal/accessserver"
)

func TestAccessServer(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Access server")
}

const (
	address = "https://access.example.com"
	key     = "gcpkms://projects/p/locations/europe-west1/keyRings/access/cryptoKeys/app/cryptoKeyVersions/1"
	role    = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata: {name: builder, namespace: access, creationTimestamp: "2030-01-01T00:00:00Z"}
spec:
  callers: workloads
  principals: [{provider: beta, subject: "system:serviceaccount:builder:builder"}]
  roles:
    - {name: runners, github: {app: {credential: runner-app, repositories: [one, two], permissions: {administration: write, metadata: read}}}, privileged: true, approval: auto, access: [install]}
`
	vault = `
apiVersion: telltale.flanksource.com/v1alpha1
kind: VaultPolicy
metadata: {name: runner-app, namespace: access, creationTimestamp: "2030-01-01T00:00:00Z"}
spec:
  revision: 1
  organizations: [acme]
  secrets: [runner-app]
  keys: [{secret: runner-app, kms: "` + key + `"}]
  operations:
    - name: github-token
      kind: issue
      github: {appId: "12", installationId: "34", permissions: {administration: write, metadata: read}}
      policy: |
        @id("runner-repositories")
        permit (principal, action, resource) when { ["one", "two"].contains(context.repository) };
`
)

type outside func(*http.Request) (int, string)

func (o outside) RoundTrip(r *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	status, body := o(r)
	recorder.WriteHeader(status)
	_, _ = recorder.WriteString(body)
	return recorder.Result(), nil
}

func resource(document string) *unstructured.Unstructured {
	GinkgoHelper()
	object := &unstructured.Unstructured{}
	Expect(yaml.Unmarshal([]byte(document), &object.Object)).To(Succeed())
	return object
}

func pemOf(key *rsa.PrivateKey) []byte {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	Expect(err).NotTo(HaveOccurred())
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

var _ = Describe("the access broker on Kubernetes", func() {
	var (
		cluster  *rsa.PrivateKey
		app      *rsa.PrivateKey
		settings map[string]string
		options  accessserver.Options
		mu       sync.Mutex
		signed   []string
		asked    []string
		log      bytes.Buffer
	)
	BeforeEach(func() {
		var err error
		cluster, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		app, err = rsa.GenerateKey(rand.Reader, 2048)
		Expect(err).NotTo(HaveOccurred())
		signed, asked = nil, nil
		log.Reset()
		number := func(n *big.Int) string { return base64.RawURLEncoding.EncodeToString(n.Bytes()) }
		keys := fmt.Sprintf(`{"keys":[{"kty":"RSA","kid":"k","alg":"RS256","use":"sig","n":%q,"e":%q}]}`, number(cluster.N), number(big.NewInt(int64(cluster.E))))
		issuers, err := json.Marshal([]map[string]string{{"name": "beta", "issuer": "https://kubernetes.default.svc.cluster.local", "audience": address, "jwks": keys}})
		Expect(err).NotTo(HaveOccurred())
		settings = map[string]string{
			"SIGN_IN":        `{"address":"` + address + `","provider":{"name":"google","issuer":"https://accounts.google.com","client_id":"c","secret":"GOOGLE_CLIENT_SECRET","require":{"hd":"example.com"}}}`,
			"ADMINISTRATORS": `[{"provider":"google","claims":{"email":"ada@example.com"}}]`,
			"ISSUERS":        string(issuers),
		}
		directory := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(directory, "SIGNING_KEY"), pemOf(cluster), 0o600)).To(Succeed())
		Expect(os.WriteFile(filepath.Join(directory, "GOOGLE_CLIENT_SECRET"), []byte("s\n"), 0o600)).To(Succeed())
		options = accessserver.Options{
			Setting: func(name string) string { return settings[name] }, Secrets: directory, Database: filepath.Join(directory, "a db?.sqlite"), Namespace: "access",
			Log: func(entry any) {
				mu.Lock()
				defer mu.Unlock()
				_ = json.NewEncoder(&log).Encode(entry)
			},
			Sign: func(_ context.Context, name string, digest []byte) ([]byte, error) {
				signed = append(signed, name)
				return rsa.SignPKCS1v15(nil, app, crypto.SHA256, digest)
			},
			Transport: outside(func(r *http.Request) (int, string) {
				if r.URL.Host == "accounts.google.com" {
					return 200, `{"issuer":"https://accounts.google.com","authorization_endpoint":"https://accounts.google.com/a","token_endpoint":"https://accounts.google.com/t","jwks_uri":"https://accounts.google.com/k","keys":[]}`
				}
				body, _ := io.ReadAll(r.Body)
				proof := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
				Expect(proof).To(HaveLen(3))
				signature, err := base64.RawURLEncoding.DecodeString(proof[2])
				Expect(err).NotTo(HaveOccurred())
				digest := sha256.Sum256([]byte(proof[0] + "." + proof[1]))
				Expect(rsa.VerifyPKCS1v15(&app.PublicKey, crypto.SHA256, digest[:], signature)).To(Succeed())
				asked = append(asked, r.Method+" "+r.URL.String()+" "+string(body))
				return 201, `{"token":"ghs_the-token","expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`
			}),
		}
	})

	start := func(documents ...string) (*accessserver.Server, *fake.FakeDynamicClient) {
		GinkgoHelper()
		var objects []runtime.Object
		for _, document := range documents {
			objects = append(objects, resource(document))
		}
		client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
			accessserver.AccessPolicies: "AccessPolicyList", accessserver.VaultPolicies: "VaultPolicyList",
		}, objects...)
		options.Resources = client
		server, err := accessserver.New(options)
		Expect(err).NotTo(HaveOccurred())
		ctx, stop := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = server.Run(ctx) }()
		DeferCleanup(func() { stop(); <-done })
		Eventually(func() int { status, _ := call(server, "GET", "/health", "", nil); return status }).Should(Equal(200))
		return server, client
	}
	token := func(subject string) string {
		GinkgoHelper()
		made := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": "https://kubernetes.default.svc.cluster.local", "aud": address, "sub": subject,
			"iat": time.Now().Unix(), "exp": time.Now().Add(10 * time.Minute).Unix()})
		made.Header["kid"] = "k"
		text, err := made.SignedString(cluster)
		Expect(err).NotTo(HaveOccurred())
		return text
	}
	wish := map[string]any{"policy": "builder", "role": "runners", "reason": "jobs", "minutes": 60, "access": "install"}
	const builder = "system:serviceaccount:builder:builder"
	grant := func(server *accessserver.Server) string {
		GinkgoHelper()
		status, answer := call(server, "POST", "/access/grants", token(builder), wish)
		Expect(status).To(Equal(200), "%v", answer)
		return answer["id"].(string)
	}
	ready := func(client *fake.FakeDynamicClient, kind schema.GroupVersionResource, name string) func() string {
		return func() string {
			object, err := client.Resource(kind).Namespace("access").Get(context.Background(), name, metav1.GetOptions{})
			if err != nil {
				return err.Error()
			}
			conditions, _, _ := unstructured.NestedSlice(object.Object, "status", "conditions")
			if len(conditions) != 1 {
				return "none"
			}
			condition := conditions[0].(map[string]any)
			return condition["status"].(string) + " " + condition["message"].(string)
		}
	}

	It("gives a workload the token of a GitHub App whose key is in a KMS, also after a restart", func() {
		server, client := start(role, vault)
		Eventually(ready(client, accessserver.VaultPolicies, "runner-app")).Should(HavePrefix("True"))
		Eventually(ready(client, accessserver.AccessPolicies, "builder")).Should(HavePrefix("True"))
		id := grant(server)
		status, answer := call(server, "POST", "/access/grants/"+id+"/credential", token(builder), nil)
		Expect(status).To(Equal(200), "%v", answer)
		Expect(answer["github"]).To(HaveKeyWithValue("token", "ghs_the-token"))
		Expect(signed).To(Equal([]string{key}))
		Expect(asked).To(HaveLen(1))
		Expect(asked[0]).To(And(HavePrefix("POST https://api.github.com/app/installations/34/access_tokens "), ContainSubstring(`"repositories":["one","two"]`)))

		again, _ := start(role, vault)
		status, _ = call(again, "POST", "/access/grants/"+id+"/credential", token(builder), nil)
		Expect(status).To(Equal(200))
		mu.Lock()
		defer mu.Unlock()
		Expect(log.String()).NotTo(Or(ContainSubstring("ghs_"), ContainSubstring("eyJ")))
	})

	It("refuses another workload", func() {
		server, _ := start(role, vault)
		status, _ := call(server, "POST", "/access/grants", token("system:serviceaccount:other:builder"), wish)
		Expect(status).To(Equal(403))
		status, _ = call(server, "POST", "/access/grants", "eyJ.x.y", wish)
		Expect(status).To(Equal(401))
	})

	It("gives no token for a repository that the VaultPolicy does not allow, whatever the role says", func() {
		server, _ := start(strings.Replace(role, "[one, two]", "[one, secret]", 1), vault)
		status, answer := call(server, "POST", "/access/grants/"+grant(server)+"/credential", token(builder), nil)
		Expect(status).To(Equal(502))
		Expect(answer["error"]).To(ContainSubstring("VaultPolicy runner-app, repository secret"))
		Expect(signed).To(BeEmpty())
	})

	DescribeTable("does not use a policy that does not hold, and says why", func(kind schema.GroupVersionResource, name, why string, documents ...string) {
		server, client := start(documents...)
		Eventually(ready(client, kind, name)).Should(And(HavePrefix("False"), ContainSubstring(why)))
		status, _ := call(server, "POST", "/access/grants", token(builder), wish)
		Expect(status).To(Equal(403))
	},
		Entry("without the key of its App", accessserver.AccessPolicies, "builder", "no VaultPolicy in use", role),
		Entry("with more permissions than the key gives", accessserver.AccessPolicies, "builder", "does not allow the permission administration: write", role, strings.Replace(vault, "administration: write", "administration: read", 1)),
		Entry("with a field that there is not", accessserver.AccessPolicies, "builder", "unknown field", role+"  surprise: 1\n", vault),
		Entry("whose secret is held in shares", accessserver.VaultPolicies, "runner-app", "in place of groups", role, vault+"  groups: [{name: a, need: 1, members: [b]}]\n"),
	)

	It("takes up a change at once, and leaves a role with the older policy", func() {
		server, client := start(role, vault)
		id := grant(server)
		policies := client.Resource(accessserver.AccessPolicies).Namespace("access")
		later := resource(strings.NewReplacer("name: builder,", "name: a-newer,", "2030-01-01", "2030-01-02").Replace(role))
		_, err := policies.Create(context.Background(), later, metav1.CreateOptions{})
		Expect(err).NotTo(HaveOccurred())
		Eventually(ready(client, accessserver.AccessPolicies, "a-newer")).Should(HavePrefix("False"))
		Consistently(ready(client, accessserver.AccessPolicies, "builder"), "200ms").Should(HavePrefix("True"))

		Expect(policies.Delete(context.Background(), "builder", metav1.DeleteOptions{})).To(Succeed())
		Eventually(func() int {
			status, _ := call(server, "POST", "/access/grants/"+id+"/credential", token(builder), nil)
			return status
		}).Should(Equal(403))
		Eventually(ready(client, accessserver.AccessPolicies, "a-newer")).Should(HavePrefix("True"))
	})

	DescribeTable("does not start", func(why string, change func()) {
		change()
		options.Resources = fake.NewSimpleDynamicClient(runtime.NewScheme())
		_, err := accessserver.New(options)
		Expect(err).To(MatchError(ContainSubstring(why)))
	},
		Entry("without a signing key", "SIGNING_KEY", func() { Expect(os.Remove(filepath.Join(options.Secrets, "SIGNING_KEY"))).To(Succeed()) }),
		Entry("without administrators", "ADMINISTRATORS is not set", func() { settings["ADMINISTRATORS"] = "" }),
		Entry("without a sign-in", "SIGN_IN is not set", func() { settings["SIGN_IN"] = "" }),
		Entry("with the Worker's Apps", "VaultPolicy with spec.keys", func() { settings["GITHUB_APPS"] = "{}" }),
	)
})

func call(server http.Handler, method, path, token string, body any) (int, map[string]any) {
	GinkgoHelper()
	var sent bytes.Buffer
	if body != nil {
		Expect(json.NewEncoder(&sent).Encode(body)).To(Succeed())
	}
	r := httptest.NewRequest(method, address+path, &sent)
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, r)
	answer := map[string]any{}
	_ = json.Unmarshal(recorder.Body.Bytes(), &answer)
	return recorder.Code, answer
}
