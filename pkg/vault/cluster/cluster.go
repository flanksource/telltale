// Package cluster asks a Kubernetes API server the few things that a vault in a pod
// and its observers need. It is plain HTTP, since all code of a vault is measured
// and trusted, and a full client is a lot of it.
package cluster

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/vault/attest"
)

// API is an API server, and who asks it.
type API struct {
	// Server is its https address, and the other two are files. The token is read
	// each time, since it changes. Left out, they are those of the pod that this runs
	// in.
	Server               string `json:"server,omitempty"`
	CertificateAuthority string `json:"certificateAuthority,omitempty"`
	Token                string `json:"token,omitempty"`
}

// mounted is where Kubernetes gives a pod its service account.
const mounted = "/var/run/secrets/kubernetes.io/serviceaccount/"

// Resolve fills in an API that is left out. One that is given in part is wrong.
func (a API) Resolve() (API, error) {
	if a == (API{}) {
		host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
		if host == "" || port == "" {
			return a, errors.New("this does not run in a pod, so give the server, certificateAuthority and token of the cluster")
		}
		return API{Server: "https://" + net.JoinHostPort(host, port), CertificateAuthority: mounted + "ca.crt", Token: mounted + "token"}, nil
	}
	if a.CertificateAuthority == "" || a.Token == "" || !strings.HasPrefix(a.Server, "https://") {
		return a, errors.New("a cluster needs the https address of its server, a certificateAuthority and a token, or none of them")
	}
	return a, nil
}

// Self is the pod that the token is of. Its own cluster gave it, so it is only read.
func (a API) Self() (*attest.Pod, error) {
	token, err := os.ReadFile(a.Token)
	if err != nil {
		return nil, err
	}
	claims := jwt.MapClaims{}
	if _, _, err := jwt.NewParser().ParseUnverified(strings.TrimSpace(string(token)), claims); err != nil {
		return nil, fmt.Errorf("%s is not a token of a service account", a.Token)
	}
	return attest.PodOf(claims)
}

// shortest is the least that an API server gives a token for.
const shortest = 10 * time.Minute

// Evidence has the cluster sign that this pod asked for an audience.
func (a API) Evidence(ctx context.Context, pod attest.Pod, audience string, lifetime time.Duration) (string, error) {
	spec := map[string]any{"audiences": []string{audience}, "expirationSeconds": int64(max(lifetime, shortest).Seconds()),
		"boundObjectRef": map[string]string{"apiVersion": "v1", "kind": "Pod", "name": pod.Name, "uid": pod.UID}}
	var answer struct {
		Status struct {
			Token string `json:"token"`
		} `json:"status"`
	}
	path := "/api/v1/namespaces/" + url.PathEscape(pod.Namespace) + "/serviceaccounts/" + url.PathEscape(pod.ServiceAccount) + "/token"
	if err := a.ask(ctx, http.MethodPost, path, map[string]any{"apiVersion": "authentication.k8s.io/v1", "kind": "TokenRequest", "spec": spec}, &answer); err != nil {
		return "", err
	}
	if answer.Status.Token == "" {
		return "", errors.New("the cluster gave no token")
	}
	return answer.Status.Token, nil
}

// Public is the issuer of the cluster's tokens, and the keys that check them.
func (a API) Public(ctx context.Context) (*attest.Cluster, error) {
	var about struct {
		Issuer string `json:"issuer"`
	}
	if err := a.ask(ctx, http.MethodGet, "/.well-known/openid-configuration", nil, &about); err != nil {
		return nil, err
	}
	known := &attest.Cluster{Issuer: about.Issuer}
	if err := a.ask(ctx, http.MethodGet, "/openid/v1/jwks", nil, known); err != nil {
		return nil, err
	}
	return known, known.Validate()
}

type container struct {
	Name    string `json:"name"`
	ImageID string `json:"imageID"`
	State   struct {
		Running *struct{} `json:"running"`
	} `json:"state"`
}

type pod struct {
	Metadata struct {
		UID               string  `json:"uid"`
		DeletionTimestamp *string `json:"deletionTimestamp"`
	} `json:"metadata"`
	Spec struct {
		ServiceAccountName  string `json:"serviceAccountName"`
		InitContainers      []any  `json:"initContainers"`
		Containers          []any  `json:"containers"`
		EphemeralContainers []any  `json:"ephemeralContainers"`
	} `json:"spec"`
	Status struct {
		InitContainers      []container `json:"initContainerStatuses"`
		Containers          []container `json:"containerStatuses"`
		EphemeralContainers []container `json:"ephemeralContainerStatuses"`
	} `json:"status"`
}

// Images are the digests of all that a pod runs or ran, as the cluster has them. A
// container beside the vault could read its files, so each of them counts.
func (a API) Images(ctx context.Context, which attest.Pod) ([]string, error) {
	var seen pod
	if err := a.ask(ctx, http.MethodGet, "/api/v1/namespaces/"+url.PathEscape(which.Namespace)+"/pods/"+url.PathEscape(which.Name), nil, &seen); err != nil {
		return nil, err
	}
	if seen.Metadata.UID != which.UID || seen.Spec.ServiceAccountName != which.ServiceAccount {
		return nil, fmt.Errorf("pod %s/%s is now another one than the one that proved itself", which.Namespace, which.Name)
	}
	if seen.Metadata.DeletionTimestamp != nil {
		return nil, fmt.Errorf("pod %s/%s is being deleted", which.Namespace, which.Name)
	}
	known := slices.Concat(seen.Status.InitContainers, seen.Status.Containers, seen.Status.EphemeralContainers)
	if want := len(seen.Spec.InitContainers) + len(seen.Spec.Containers) + len(seen.Spec.EphemeralContainers); len(known) != want || len(seen.Spec.Containers) == 0 {
		return nil, fmt.Errorf("the cluster knows what %d of the %d containers of the pod run", len(known), want)
	}
	var images []string
	for _, one := range known {
		_, digest, found := strings.Cut(one.ImageID, "@")
		if !found || !strings.HasPrefix(digest, "sha256:") {
			return nil, fmt.Errorf("the cluster does not say by its digest which image container %s runs: %q", one.Name, one.ImageID)
		}
		images = append(images, digest)
	}
	for _, one := range seen.Status.Containers {
		if one.State.Running == nil {
			return nil, fmt.Errorf("container %s does not run", one.Name)
		}
	}
	slices.Sort(images)
	return slices.Compact(images), nil
}

func (a API) ask(ctx context.Context, method, path string, body, into any) error {
	authority, err := os.ReadFile(a.CertificateAuthority)
	if err != nil {
		return err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(authority) {
		return fmt.Errorf("%s has no certificate", a.CertificateAuthority)
	}
	token, err := os.ReadFile(a.Token)
	if err != nil {
		return err
	}
	var text []byte
	if body != nil {
		if text, err = json.Marshal(body); err != nil {
			return err
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(a.Server, "/")+path, bytes.NewReader(text))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}
	// It would send the token to somewhere else.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("the API server redirects") }
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		var status struct{ Message string }
		_ = json.Unmarshal(answer, &status)
		return fmt.Errorf("the API server answers %s %s with status %d: %s", method, path, response.StatusCode, status.Message)
	}
	if err := json.Unmarshal(answer, into); err != nil {
		return fmt.Errorf("the API server's answer to %s %s: %w", method, path, err)
	}
	return nil
}
