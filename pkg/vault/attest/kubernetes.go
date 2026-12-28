package attest

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Cluster is what somebody has to know of a Kubernetes cluster to check its
// service account tokens without asking it: a phone can't reach most of them.
type Cluster struct {
	Issuer string `json:"issuer"`
	// Keys are the public keys that it signs with.
	Keys []TokenKey `json:"keys"`
}

// TokenKey is a public key as in the key set of an issuer. It has no field for a
// private one, so that nobody can enrol that by mistake.
type TokenKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	Crv string `json:"crv,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
}

// Pod is what a cluster says in a token of the pod that it is bound to. It says
// nothing of what the pod runs.
type Pod struct {
	Namespace      string
	ServiceAccount string
	Name           string
	UID            string
}

// mostKeys is more than a cluster has while it changes its keys.
const mostKeys = 16

// Validate checks that every key is one that can be used, and is there once.
func (c Cluster) Validate() error {
	if len(c.Keys) == 0 || len(c.Keys) > mostKeys {
		return fmt.Errorf("a cluster needs 1 to %d public keys of its tokens, not %d", mostKeys, len(c.Keys))
	}
	seen := map[string]bool{}
	for _, key := range c.Keys {
		if key.Kid == "" || seen[key.Kid] {
			return fmt.Errorf("key %q of the cluster needs a kid of its own", key.Kid)
		}
		seen[key.Kid] = true
		if _, err := (Cluster{Issuer: c.Issuer, Keys: []TokenKey{key}}).verifier("any"); err != nil {
			return fmt.Errorf("key %q of the cluster: %w", key.Kid, err)
		}
	}
	return nil
}

// verifier has the keys in it, and reads them from nowhere.
func (c Cluster) verifier(audience string) (*identity.Verifier, error) {
	keys, err := json.Marshal(map[string]any{"keys": c.Keys})
	if err != nil {
		return nil, err
	}
	return identity.New(identity.Config{Name: "kubernetes", Issuer: c.Issuer, Audience: audience, JWKS: string(keys)}, nil)
}

// Kubernetes verifies a token that a cluster made for one audience alone, and
// gives the pod that it is bound to.
func Kubernetes(token string, cluster Cluster, audience string, window Window) (*Pod, error) {
	verifier, err := cluster.verifier(audience)
	if err != nil {
		return nil, err
	}
	caller, err := verifier.Verify(token)
	if err != nil {
		return nil, fmt.Errorf("the token of the cluster: %w", err)
	}
	if audiences, err := caller.Claims.GetAudience(); err != nil || len(audiences) != 1 {
		return nil, errors.New("the token of the cluster is for other uses as well")
	}
	made, err := caller.Claims.GetIssuedAt()
	if err != nil || made == nil {
		return nil, errors.New("the token of the cluster does not say when it was made")
	}
	if made.Before(window.From) || made.After(window.To) {
		return nil, fmt.Errorf("the token of the cluster is of %s, not between %s and %s", made.UTC().Format(time.RFC3339), window.From.UTC().Format(time.RFC3339), window.To.UTC().Format(time.RFC3339))
	}
	pod, err := PodOf(caller.Claims)
	if err != nil {
		return nil, err
	}
	if want := "system:serviceaccount:" + pod.Namespace + ":" + pod.ServiceAccount; caller.Subject != want {
		return nil, fmt.Errorf("the token of the cluster is of %s, and says that it is of %s", caller.Subject, want)
	}
	return pod, nil
}

// PodOf reads the pod from the claims of a token.
func PodOf(claims map[string]any) (*Pod, error) {
	text, err := json.Marshal(claims["kubernetes.io"])
	if err != nil {
		return nil, err
	}
	type named struct{ Name, UID string }
	var said struct {
		Namespace      string `json:"namespace"`
		ServiceAccount named  `json:"serviceaccount"`
		Pod            named  `json:"pod"`
	}
	if err := json.Unmarshal(text, &said); err != nil {
		return nil, fmt.Errorf("the token of the cluster: %w", err)
	}
	pod := &Pod{Namespace: said.Namespace, ServiceAccount: said.ServiceAccount.Name, Name: said.Pod.Name, UID: said.Pod.UID}
	if pod.Namespace == "" || pod.ServiceAccount == "" || pod.Name == "" || pod.UID == "" {
		return nil, errors.New("the token of the cluster is not bound to a pod")
	}
	return pod, nil
}
