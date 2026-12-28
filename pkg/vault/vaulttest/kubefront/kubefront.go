// Package kubefront stands in for the API server of a Kubernetes cluster: it signs
// tokens for pods, says what they run, and lets each service account do only what
// its Role would.
package kubefront

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/cluster"
)

// Issuer is what most clusters have.
const Issuer = "https://kubernetes.default.svc.cluster.local"

// Pod is one that runs. Images are those of its containers, as the cluster
// reports them.
type Pod struct {
	attest.Pod
	Images []string
}

// Front is a cluster.
type Front struct {
	*httptest.Server
	key *ecdsa.PrivateKey

	mu   sync.Mutex
	pods map[string]*Pod
	// Readers are the service accounts, as namespace/name, that may read pods.
	readers []string
}

// New starts a cluster without pods.
func New() (*Front, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	f := &Front{key: key, pods: map[string]*Pod{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) { answer(w, map[string]string{"issuer": Issuer}) })
	mux.HandleFunc("GET /openid/v1/jwks", func(w http.ResponseWriter, _ *http.Request) { answer(w, map[string]any{"keys": f.Cluster().Keys}) })
	mux.HandleFunc("POST /api/v1/namespaces/{namespace}/serviceaccounts/{name}/token", f.request)
	mux.HandleFunc("GET /api/v1/namespaces/{namespace}/pods/{name}", f.pod)
	f.Server = httptest.NewTLSServer(mux)
	return f, nil
}

// Cluster is what a member has of it.
func (f *Front) Cluster() attest.Cluster {
	point, err := f.key.PublicKey.Bytes()
	if err != nil {
		panic(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	return attest.Cluster{Issuer: Issuer, Keys: []attest.TokenKey{{Kty: "EC", Kid: "front", Use: "sig", Alg: "ES256", Crv: "P-256", X: encode(point[1:33]), Y: encode(point[33:])}}}
}

// Allow lets a service account read the pods.
func (f *Front) Allow(namespace, serviceAccount string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readers = append(f.readers, namespace+"/"+serviceAccount)
}

// Run starts a pod, in place of one with the same name, and mounts what Kubernetes
// would into a directory.
func (f *Front) Run(p Pod, directory string) (cluster.API, error) {
	p.UID = rand.Text()
	f.mu.Lock()
	f.pods[p.Namespace+"/"+p.Name] = &p
	f.mu.Unlock()
	api := cluster.API{Server: f.URL, CertificateAuthority: filepath.Join(directory, "ca.crt"), Token: filepath.Join(directory, "token")}
	authority := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.Certificate().Raw})
	if err := os.WriteFile(api.CertificateAuthority, authority, 0o600); err != nil {
		return api, err
	}
	return api, os.WriteFile(api.Token, []byte(f.Sign(Token{Pod: p.Pod, Audiences: []string{Issuer}, Until: time.Now().Add(time.Hour)})), 0o600)
}

// Change has a pod run something else.
func (f *Front) Change(namespace, name string, images ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pods[namespace+"/"+name].Images = images
}

// Token is what a token says. At is now, and Issuer that of the cluster, unless
// they are given.
type Token struct {
	attest.Pod
	Issuer    string
	Audiences []string
	At, Until time.Time
}

// Sign makes any token, also one that no cluster would.
func (f *Front) Sign(t Token) string {
	if t.Issuer == "" {
		t.Issuer = Issuer
	}
	if t.At.IsZero() {
		t.At = time.Now()
	}
	about := map[string]any{"namespace": t.Namespace, "serviceaccount": map[string]string{"name": t.ServiceAccount, "uid": "account"}}
	if t.UID != "" {
		about["pod"] = map[string]string{"name": t.Name, "uid": t.UID}
	}
	token := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{"iss": t.Issuer, "aud": t.Audiences, "sub": "system:serviceaccount:" + t.Namespace + ":" + t.ServiceAccount,
		"iat": t.At.Unix(), "nbf": t.At.Unix(), "exp": t.Until.Unix(), "jti": rand.Text(), "kubernetes.io": about})
	token.Header["kid"] = "front"
	signed, err := token.SignedString(f.key)
	if err != nil {
		panic(err)
	}
	return signed
}

func answer(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func refuse(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	answer(w, map[string]string{"kind": "Status", "message": message})
}

// caller is whose token a request has.
func (f *Front) caller(r *http.Request) *attest.Pod {
	claims := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), claims, func(*jwt.Token) (any, error) { return &f.key.PublicKey, nil },
		jwt.WithAudience(Issuer), jwt.WithIssuer(Issuer), jwt.WithExpirationRequired()); err != nil {
		return nil
	}
	pod, err := attest.PodOf(claims)
	if err != nil {
		return nil
	}
	return pod
}

func (f *Front) request(w http.ResponseWriter, r *http.Request) {
	var asked struct {
		Spec struct {
			Audiences         []string
			ExpirationSeconds int64
			BoundObjectRef    struct{ Kind, Name, UID string }
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&asked); err != nil || asked.Spec.ExpirationSeconds < 600 {
		refuse(w, http.StatusUnprocessableEntity, "spec.expirationSeconds: may not specify a duration less than 10 minutes")
		return
	}
	by, namespace, name := f.caller(r), r.PathValue("namespace"), r.PathValue("name")
	if by == nil || by.Namespace != namespace || by.ServiceAccount != name {
		refuse(w, http.StatusForbidden, "cannot create resource serviceaccounts/token")
		return
	}
	f.mu.Lock()
	bound := f.pods[namespace+"/"+asked.Spec.BoundObjectRef.Name]
	f.mu.Unlock()
	if bound == nil || asked.Spec.BoundObjectRef.Kind != "Pod" || bound.UID != asked.Spec.BoundObjectRef.UID || bound.ServiceAccount != name {
		refuse(w, http.StatusConflict, "the UID in the bound object reference does not match")
		return
	}
	token := f.Sign(Token{Pod: bound.Pod, Audiences: asked.Spec.Audiences, Until: time.Now().Add(time.Duration(asked.Spec.ExpirationSeconds) * time.Second)})
	w.WriteHeader(http.StatusCreated)
	answer(w, map[string]any{"status": map[string]string{"token": token}})
}

func (f *Front) pod(w http.ResponseWriter, r *http.Request) {
	by := f.caller(r)
	f.mu.Lock()
	defer f.mu.Unlock()
	if by == nil || !slices.Contains(f.readers, by.Namespace+"/"+by.ServiceAccount) {
		refuse(w, http.StatusForbidden, "cannot get resource pods")
		return
	}
	pod := f.pods[r.PathValue("namespace")+"/"+r.PathValue("name")]
	if pod == nil {
		refuse(w, http.StatusNotFound, "pod not found")
		return
	}
	var containers, statuses []any
	for _, image := range pod.Images {
		containers = append(containers, map[string]string{"image": "ghcr.io/flanksource/telltale:v1"})
		statuses = append(statuses, map[string]any{"name": "vault", "imageID": image, "state": map[string]any{"running": map[string]string{"startedAt": "2026-01-01T00:00:00Z"}}})
	}
	answer(w, map[string]any{"metadata": map[string]string{"name": pod.Name, "uid": pod.UID}, "spec": map[string]any{"serviceAccountName": pod.ServiceAccount, "containers": containers}, "status": map[string]any{"containerStatuses": statuses}})
}
