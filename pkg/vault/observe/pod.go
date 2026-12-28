package observe

import (
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// pod looks at a vault on Kubernetes. The vault proves which pod it is, and this
// observer asks the cluster, with rights of its own, what that pod runs.
func (o *Observer) pod(ctx context.Context, t *target, seen *vault.Observation) {
	pod, err := o.identifyPod(ctx, t)
	if err != nil {
		seen.Checks = unproven(t.trust, err)
		return
	}
	seen.Instance = pod.UID
	seen.Checks[policy.CheckIdentity], seen.Checks[policy.CheckMeasurements] = "", ""
	images, err := o.images(ctx, t.member.ID(), *pod)
	if err == nil {
		seen.Reported = &vault.Reported{By: vault.ByCluster, Images: images}
		err = seen.Reported.Accepted(t.trust)
	}
	if err != nil {
		seen.Checks[policy.CheckMeasurements] = err.Error()
	}
}

func (o *Observer) identifyPod(ctx context.Context, t *target) (*attest.Pod, error) {
	challenge := vault.Challenge{Vault: t.member.ID(), Nonce: []byte(rand.Text())}
	proof, err := o.challenge(ctx, t.member.URL, challenge)
	if err != nil {
		return nil, err
	}
	return t.member.Kubernetes.Pod([]byte(proof.Token), vault.ProofData(challenge, "", t.member.SignKey), attest.Recent(o.Node.Now(), 5*time.Minute))
}

func (o *Observer) images(ctx context.Context, name string, pod attest.Pod) ([]string, error) {
	api, known := o.Clusters[name]
	if !known {
		return nil, fmt.Errorf("this observer has no access to the cluster of %s, so it can't see what the pod runs: name it in clusters", name)
	}
	return api.Images(ctx, pod)
}
