package accessserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/flanksource/telltale/internal/accessresources"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

// Resources are the kinds that a server reads.
var (
	AccessPolicies = accessresources.AccessPolicies
	VaultPolicies  = schema.GroupVersionResource{Group: policy.Group, Version: policy.Version, Resource: vaultpolicy.Plural}
)

// retry is how long a status that could not be written waits.
const retry = time.Minute

// policies are the AccessPolicy and VaultPolicy resources of one namespace, as they
// are now. One that does not hold grants nothing, and its status says why.
type policies struct {
	resources dynamic.Interface
	namespace string
	log       func(any)
	// opens refuses roles that the broker cannot open.
	opens func([]access.AccessPolicy) error

	follower *accessresources.Follower
	needed   []schema.GroupVersionResource
	// clusters are those of Connection resources, or nil without any.
	clusters *clusters

	mu     sync.RWMutex
	synced bool
	roles  []access.AccessPolicy
	vaults []*vaultpolicy.VaultPolicy
}

func newPolicies(resources dynamic.Interface, namespace string, clusters *clusters, log func(any)) (*policies, error) {
	p := &policies{resources: resources, namespace: namespace, log: log, clusters: clusters, needed: []schema.GroupVersionResource{AccessPolicies, VaultPolicies}}
	if clusters != nil {
		p.needed = append(p.needed, accessresources.Connections)
	}
	var sources []accessresources.Source
	for _, kind := range p.needed {
		sources = append(sources, accessresources.Source{Kind: kind, Namespace: namespace})
	}
	var err error
	p.follower, err = accessresources.New(resources, sources...)
	return p, err
}

// run follows the resources until ctx is done.
func (p *policies) run(ctx context.Context) error {
	return p.follower.Run(ctx, retry, p.reconcile, p.needed...)
}

// ready is whether the resources were read once.
func (p *policies) ready() error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if !p.synced {
		return errors.New("the policies have not been read from Kubernetes yet")
	}
	return nil
}

func (p *policies) current(context.Context) ([]access.AccessPolicy, error) {
	if err := p.ready(); err != nil {
		return nil, err
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.roles, nil
}

// vault is the policy in force for a secret.
func (p *policies) vault(secret string) *vaultpolicy.VaultPolicy {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, one := range p.vaults {
		if one.Has(secret) {
			return one
		}
	}
	return nil
}

// reconcile takes up the resources as they are now. The oldest come first, so that
// a new one cannot take a role or a secret from another.
func (p *policies) reconcile(ctx context.Context) {
	if p.clusters != nil {
		p.clusters.take(ctx, p.follower.Objects(accessresources.Connections))
	}
	var vaults []*vaultpolicy.VaultPolicy
	keys := p.follower.Objects(VaultPolicies)
	refused := make([]error, len(keys))
	for i, object := range keys {
		one, err := accessresources.Decode(object, vaultpolicy.Decode)
		if err == nil {
			err = usable(one, vaults)
		}
		if refused[i] = err; err == nil {
			vaults = append(vaults, one)
		}
	}
	p.mu.Lock()
	p.vaults = vaults
	p.mu.Unlock()
	for i, object := range keys {
		p.report(ctx, VaultPolicies, object, refused[i])
	}

	// Whether a role can be opened depends on the keys and clusters, which are taken up
	// by now.
	offers := p.follower.Objects(AccessPolicies)
	roles, refused := accessresources.Accept(offers, func(_ *unstructured.Unstructured, one *access.AccessPolicy) error {
		return p.opens([]access.AccessPolicy{*one})
	})
	p.mu.Lock()
	p.roles, p.synced = roles, true
	p.mu.Unlock()
	for i, object := range offers {
		p.report(ctx, AccessPolicies, object, refused[i])
	}
}

func usable(one *vaultpolicy.VaultPolicy, before []*vaultpolicy.VaultPolicy) error {
	if err := one.Validate(); err != nil {
		return err
	}
	if len(one.Spec.Keys) == 0 {
		return errors.New("an access broker can only use secrets that spec.keys says where to have: this policy is for vaults")
	}
	for _, other := range before {
		for _, secret := range one.Spec.Secrets {
			if other.Has(secret) {
				return fmt.Errorf("secret %s has an older policy, %s", secret, other.Name)
			}
		}
	}
	return nil
}

// report writes whether a resource is in use into its status, if that is new.
func (p *policies) report(ctx context.Context, kind schema.GroupVersionResource, object *unstructured.Unstructured, refused error) {
	condition := map[string]any{"type": "Ready", "status": "True", "reason": "InUse", "message": "The access broker uses it", "observedGeneration": object.GetGeneration()}
	if refused != nil {
		condition["status"], condition["reason"], condition["message"] = "False", "Refused", strings.ReplaceAll(refused.Error(), "\n", "; ")
	}
	before, _, _ := unstructured.NestedSlice(object.Object, "status", "conditions")
	if len(before) == 1 {
		if was, ok := before[0].(map[string]any); ok && !differs(was, condition) {
			return
		}
	}
	condition["lastTransitionTime"] = metav1.Now().UTC().Format(time.RFC3339)
	changed := object.DeepCopy()
	if err := unstructured.SetNestedSlice(changed.Object, []any{condition}, "status", "conditions"); err != nil {
		p.log(event{Event: "policy", Kind: kind.Resource, Name: object.GetName(), Error: err.Error()})
		return
	}
	entry := event{Event: "policy", Kind: kind.Resource, Name: object.GetName(), Ready: refused == nil, Reason: condition["message"].(string)}
	_, err := p.resources.Resource(kind).Namespace(p.namespace).UpdateStatus(ctx, changed, metav1.UpdateOptions{})
	// Somebody changed or removed it since, which is about to be looked at.
	if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
		return
	}
	if err != nil {
		entry.Error = "write its status: " + err.Error()
	}
	p.log(entry)
}

func differs(was, now map[string]any) bool {
	for name, value := range now {
		if was[name] != value {
			return true
		}
	}
	return false
}

// event is one line of the log about a policy.
type event struct {
	Event  string `json:"event"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Ready  bool   `json:"ready"`
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
}
