package accessserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/transform"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

// Resources are the kinds that a server reads.
var (
	AccessPolicies = schema.GroupVersionResource{Group: policy.Group, Version: policy.Version, Resource: access.Plural}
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

	informers map[schema.GroupVersionResource]cache.SharedIndexInformer
	changed   chan struct{}

	mu     sync.RWMutex
	synced bool
	roles  []access.AccessPolicy
	vaults []*vaultpolicy.VaultPolicy
}

func newPolicies(resources dynamic.Interface, namespace string, log func(any)) (*policies, error) {
	p := &policies{resources: resources, namespace: namespace, log: log, changed: make(chan struct{}, 1), informers: map[schema.GroupVersionResource]cache.SharedIndexInformer{}}
	changed := func() {
		select {
		case p.changed <- struct{}{}:
		default:
		}
	}
	for _, kind := range []schema.GroupVersionResource{AccessPolicies, VaultPolicies} {
		informer := dynamicinformer.NewFilteredDynamicInformer(resources, kind, namespace, 0, cache.Indexers{}, nil).Informer()
		if _, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
			AddFunc: func(any) { changed() }, UpdateFunc: func(any, any) { changed() }, DeleteFunc: func(any) { changed() },
		}); err != nil {
			return nil, err
		}
		p.informers[kind] = informer
	}
	return p, nil
}

// run follows the resources until ctx is done.
func (p *policies) run(ctx context.Context) error {
	var synced []cache.InformerSynced
	for _, informer := range p.informers {
		go informer.RunWithContext(ctx)
		synced = append(synced, informer.HasSynced)
	}
	if !cache.WaitForCacheSync(ctx.Done(), synced...) {
		return context.Cause(ctx)
	}
	for {
		p.reconcile(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-p.changed:
		case <-time.After(retry):
		}
	}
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
	var vaults []*vaultpolicy.VaultPolicy
	keys := p.objects(VaultPolicies)
	refused := make([]error, len(keys))
	for i, object := range keys {
		one, err := decode(object, vaultpolicy.Decode)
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

	// Whether a role can be opened depends on the keys, which are taken up by now.
	var roles []access.AccessPolicy
	offers := p.objects(AccessPolicies)
	refused = make([]error, len(offers))
	for i, object := range offers {
		one, err := decode(object, access.Decode)
		if err == nil {
			err = errors.Join(access.Validate(append(slices.Clone(roles), *one)), one.CheckTransforms(transform.Check))
		}
		if err == nil {
			err = p.opens([]access.AccessPolicy{*one})
		}
		if refused[i] = err; err == nil {
			roles = append(roles, *one)
		}
	}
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

func (p *policies) objects(kind schema.GroupVersionResource) []*unstructured.Unstructured {
	var objects []*unstructured.Unstructured
	for _, item := range p.informers[kind].GetStore().List() {
		objects = append(objects, item.(*unstructured.Unstructured))
	}
	slices.SortFunc(objects, func(a, b *unstructured.Unstructured) int {
		return cmp.Or(a.GetCreationTimestamp().Compare(b.GetCreationTimestamp().Time), strings.Compare(a.GetName(), b.GetName()))
	})
	return objects
}

// decode reads a resource as its file is read, which has no status.
func decode[T any](object *unstructured.Unstructured, read func([]byte) (*T, error)) (*T, error) {
	document := object.DeepCopy()
	delete(document.Object, "status")
	document.SetManagedFields(nil)
	data, err := document.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return read(data)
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
