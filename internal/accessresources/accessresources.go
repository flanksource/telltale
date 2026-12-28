// Package accessresources follows the resources that an access broker and an access
// gateway are made from, as they are in Kubernetes now. It writes nothing.
package accessresources

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/transform"
)

// Resources of others that both read.
var (
	AccessPolicies = schema.GroupVersionResource{Group: policy.Group, Version: policy.Version, Resource: access.Plural}
	Connections    = schema.GroupVersionResource{Group: "mission-control.flanksource.com", Version: "v1", Resource: "connections"}
)

// Source are the resources of one kind in one namespace.
type Source struct {
	Kind      schema.GroupVersionResource
	Namespace string
}

// Follower knows the resources of its sources, each of another kind.
type Follower struct {
	informers map[schema.GroupVersionResource]cache.SharedIndexInformer
	changed   chan struct{}
}

func New(resources dynamic.Interface, sources ...Source) (*Follower, error) {
	f := &Follower{changed: make(chan struct{}, 1), informers: map[schema.GroupVersionResource]cache.SharedIndexInformer{}}
	for _, source := range sources {
		informer := dynamicinformer.NewFilteredDynamicInformer(resources, source.Kind, source.Namespace, 0, cache.Indexers{}, nil).Informer()
		if _, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
			AddFunc: func(any) { f.Again() }, UpdateFunc: func(any, any) { f.Again() }, DeleteFunc: func(any) { f.Again() },
		}); err != nil {
			return nil, err
		}
		f.informers[source.Kind] = informer
	}
	return f, nil
}

// Again has Run call reconcile once more.
func (f *Follower) Again() {
	select {
	case f.changed <- struct{}{}:
	default:
	}
}

// Run calls reconcile once the resources of the needed kinds were read, then after each
// change of any, and otherwise every so often. It ends with ctx.
func (f *Follower) Run(ctx context.Context, every time.Duration, reconcile func(context.Context), needed ...schema.GroupVersionResource) error {
	var synced []cache.InformerSynced
	for kind, informer := range f.informers {
		go informer.RunWithContext(ctx)
		if slices.Contains(needed, kind) {
			synced = append(synced, informer.HasSynced)
			continue
		}
		go func() {
			if cache.WaitForCacheSync(ctx.Done(), informer.HasSynced) {
				f.Again()
			}
		}()
	}
	if !cache.WaitForCacheSync(ctx.Done(), synced...) {
		return context.Cause(ctx)
	}
	for {
		reconcile(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-f.changed:
		case <-time.After(every):
		}
	}
}

// Read is whether the resources of a kind were read once.
func (f *Follower) Read(kind schema.GroupVersionResource) bool { return f.informers[kind].HasSynced() }

// Objects are the resources of a kind. The oldest come first, so that a new one cannot
// take a name from another.
func (f *Follower) Objects(kind schema.GroupVersionResource) []*unstructured.Unstructured {
	var objects []*unstructured.Unstructured
	for _, item := range f.informers[kind].GetStore().List() {
		objects = append(objects, item.(*unstructured.Unstructured))
	}
	slices.SortFunc(objects, func(a, b *unstructured.Unstructured) int {
		return cmp.Or(a.GetCreationTimestamp().Compare(b.GetCreationTimestamp().Time), strings.Compare(a.GetName(), b.GetName()))
	})
	return objects
}

// Decode reads a resource as its file is read, which has no status.
func Decode[T any](object *unstructured.Unstructured, read func([]byte) (*T, error)) (*T, error) {
	document := object.DeepCopy()
	delete(document.Object, "status")
	document.SetManagedFields(nil)
	data, err := document.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return read(data)
}

// Accept has the policies that hold beside those before them, and for each object why it
// does not, or nil. more is what else a policy has to pass.
func Accept(objects []*unstructured.Unstructured, more func(*unstructured.Unstructured, *access.AccessPolicy) error) (accepted []access.AccessPolicy, refused []error) {
	refused = make([]error, len(objects))
	for i, object := range objects {
		one, err := Decode(object, access.Decode)
		if err == nil {
			err = errors.Join(access.Validate(append(slices.Clone(accepted), *one)), one.CheckTransforms(transform.Check))
		}
		if err == nil {
			err = more(object, one)
		}
		if refused[i] = err; err == nil {
			accepted = append(accepted, *one)
		}
	}
	return accepted, refused
}
