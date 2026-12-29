package vault

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Kubernetes is which pods a vault can be. The keys of its cluster are part of what
// the administrators sign, since a holder can't ask the cluster, and has no reason
// to believe the vault. A cluster that changes them needs its vault enrolled again.
type Kubernetes struct {
	attest.Cluster `json:",inline"`
	Namespace      string `json:"namespace"`
	ServiceAccount string `json:"serviceAccount"`
}

func (k *Kubernetes) validate() error {
	for name, value := range map[string]string{"issuer": k.Issuer, "namespace": k.Namespace, "serviceAccount": k.ServiceAccount} {
		if value == "" || strings.ContainsAny(value, " \n") {
			return fmt.Errorf("a vault on Kubernetes needs its %s", name)
		}
	}
	if strings.ContainsAny(k.Namespace+k.ServiceAccount, ":/") {
		return errors.New("a namespace and a service account have no : or / in their names")
	}
	return k.Cluster.Validate()
}

// ClusterAudience is the aud of a token that is evidence for one offer or proof, by
// its OfferData or ProofData. Nobody can use it for another.
func ClusterAudience(data []byte) string {
	return "telltale-vault-evidence:" + hex.EncodeToString(data)
}

// Pod verifies the token that a vault gave as evidence, and gives the pod that it is
// bound to. What the pod runs is not in it: only an observer can ask the cluster.
func (k *Kubernetes) Pod(token, data []byte, window attest.Window) (*attest.Pod, error) {
	pod, err := attest.Kubernetes(string(token), k.Cluster, ClusterAudience(data), window)
	if err != nil {
		return nil, fmt.Errorf("%w (if the cluster has new keys, enrol the vault again)", err)
	}
	if pod.Namespace != k.Namespace || pod.ServiceAccount != k.ServiceAccount {
		return nil, fmt.Errorf("the pod has service account %s/%s, not %s/%s", pod.Namespace, pod.ServiceAccount, k.Namespace, k.ServiceAccount)
	}
	return pod, nil
}

// On is what a vault runs on. Nothing else runs on anything.
func (m *Member) On() policy.Platform {
	switch {
	case m.AWS != nil:
		return policy.AWSNitro
	case m.Kubernetes != nil:
		return policy.Kubernetes
	}
	return ""
}

// Reported is what a cluster says that a pod runs.
type Reported struct {
	// By says whose word it is, for whoever reads the ledger.
	By     string   `json:"by"`
	Images []string `json:"images"`
}

// ByCluster is Reported.By.
const ByCluster = "the API server of the pod's cluster, and nothing attests it"

// Accepted checks that everything in the pod is a release that a trust accepts.
func (r *Reported) Accepted(trust *policy.Trust) error {
	if r == nil || len(r.Images) == 0 {
		return errors.New("nobody saw what the pod runs")
	}
	for _, image := range r.Images {
		if !trust.AcceptsImage(image) {
			return fmt.Errorf("its cluster says that the pod runs %s, which the policy does not accept", image)
		}
	}
	return nil
}

// Caution is what somebody has to know who relies on a member, or nothing.
func (m *Member) Caution() string {
	if m.Kubernetes == nil {
		return ""
	}
	return fmt.Sprintf("%s is a pod in the Kubernetes cluster %s. Whoever administers that cluster, its nodes or its volumes could use its shares, and read a secret while it uses it. Only the cluster says what the pod runs.", m.ID(), m.Kubernetes.Issuer)
}

// Cautions are those of what administrators are about to sign.
func Cautions(signed *Signed) ([]string, error) {
	statement, err := signed.Statement()
	if err != nil {
		return nil, err
	}
	switch statement.Kind {
	case KindMember:
		var member Member
		if err := statement.Read(KindMember, &member); err != nil {
			return nil, err
		}
		if caution := member.Caution(); caution != "" {
			return []string{caution}, nil
		}
	case KindAdministrators:
		var body Administrators
		if err := statement.Read(KindAdministrators, &body); err != nil {
			return nil, err
		}
		if len(body.Admins) == 1 {
			return []string{"If " + body.Admins[0].Name + " loses their key, nobody can manage this vault again."}, nil
		}
		people := map[string]bool{}
		for _, admin := range body.Admins {
			people[admin.Person] = true
		}
		if body.Need == len(people) && body.Need > 1 {
			return []string{"Everybody has to sign, so if one person loses their keys, nobody can manage this vault again."}, nil
		}
		if body.Need == 1 {
			return []string{"Any administrator can remove the others, also from a stolen device."}, nil
		}
	case KindPolicy:
		var body Policy
		if err := statement.Read(KindPolicy, &body); err != nil {
			return nil, err
		}
		return body.Policy.Cautions(), nil
	}
	return nil, nil
}
