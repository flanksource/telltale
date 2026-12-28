package accessoperator

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	fieldOwner = "telltale-access-operator"
	// again is how often everything is applied without a change: the operator does not
	// watch gateways of the Gateway API, which a cluster need not have.
	again = 10 * time.Minute
)

// errRefused is of a resource that has to change before trying again helps.
type errRefused struct{ error }

// maker makes the objects that one kind of resource needs, and says in the status of
// the resource how they are.
type maker struct {
	client.Client
	// direct reads what the cache does not have.
	direct client.Reader
	scheme *runtime.Scheme
	// what is the resource in messages.
	what string
}

// claim is how an object says which resource it is of.
type claim interface {
	owns(found metav1.Object) bool
	sign(one metav1.Object) error
}

// controlled objects are in the namespace of their resource, and go with it.
type controlled struct {
	owner  *unstructured.Unstructured
	scheme *runtime.Scheme
}

func (c controlled) owns(found metav1.Object) bool { return metav1.IsControlledBy(found, c.owner) }
func (c controlled) sign(one metav1.Object) error {
	return controllerutil.SetControllerReference(c.owner, one, c.scheme)
}

func (m *maker) controlledBy(owner *unstructured.Unstructured) claim {
	return controlled{owner, m.scheme}
}

// finish says in the status how it went, and when to look again.
func (m *maker) finish(ctx context.Context, object *unstructured.Unstructured, condition metav1.Condition, err error) (ctrl.Result, error) {
	// Somebody changed it since.
	if apierrors.IsConflict(err) {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}
	if err != nil {
		condition = metav1.Condition{Status: metav1.ConditionFalse, Reason: "Failed", Message: err.Error()}
		if refused := (errRefused{}); errors.As(err, &refused) {
			condition.Reason, err = "Refused", nil
		}
	}
	return ctrl.Result{RequeueAfter: again}, errors.Join(err, m.report(ctx, object, condition))
}

// workload is what runs a resource: a Deployment with all that it needs.
type workload struct {
	name    client.ObjectKey
	objects []client.Object
	// unwanted are the kinds that an earlier spec had an object of with that name.
	unwanted []schema.GroupVersionKind
}

// run makes a workload, and is how it is.
func (m *maker) run(ctx context.Context, owner *unstructured.Unstructured, w workload) (metav1.Condition, error) {
	var none metav1.Condition
	by := m.controlledBy(owner)
	for _, one := range w.objects {
		if err := m.apply(ctx, by, one); err != nil {
			return none, err
		}
	}
	for _, kind := range w.unwanted {
		if err := m.remove(ctx, by, kind, w.name); err != nil {
			return none, err
		}
	}
	// What was just applied may not be in the cache yet.
	var deployment appsv1.Deployment
	if err := m.direct.Get(ctx, w.name, &deployment); err != nil {
		return none, err
	}
	return m.state(&deployment), nil
}

// apply makes one object. It never takes over one that is of somebody else. The volume
// is left without an owner, so that the record of the grants outlives the resource, and
// a broker that is made again finds it.
func (m *maker) apply(ctx context.Context, by claim, one client.Object) error {
	kind := one.GetObjectKind().GroupVersionKind()
	if _, volume := one.(*corev1.PersistentVolumeClaim); !volume {
		if err := m.owned(ctx, by, one); err != nil {
			return fmt.Errorf("%s: %w", kind.Kind, err)
		}
		if err := by.sign(one); err != nil {
			return fmt.Errorf("%s: %w", kind.Kind, err)
		}
	}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(one)
	if err != nil {
		return fmt.Errorf("%s: %w", kind.Kind, err)
	}
	delete(content, "status")
	if err := m.Apply(ctx, client.ApplyConfigurationFromUnstructured(&unstructured.Unstructured{Object: content}), client.FieldOwner(fieldOwner), client.ForceOwnership); err != nil {
		return fmt.Errorf("%s: %w", kind.Kind, err)
	}
	return nil
}

// owned refuses an object of that name that is of somebody else.
func (m *maker) owned(ctx context.Context, by claim, one client.Object) error {
	found := &metav1.PartialObjectMetadata{}
	found.SetGroupVersionKind(one.GetObjectKind().GroupVersionKind())
	if err := m.direct.Get(ctx, client.ObjectKeyFromObject(one), found); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !by.owns(found) {
		return fmt.Errorf("there is a %s that this %s did not make; remove it or choose another name", found.Name, m.what)
	}
	return nil
}

// remove deletes an object if it is there and not of somebody else.
func (m *maker) remove(ctx context.Context, by claim, kind schema.GroupVersionKind, name client.ObjectKey) error {
	found := &metav1.PartialObjectMetadata{}
	found.SetGroupVersionKind(kind)
	err := m.direct.Get(ctx, name, found)
	if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", kind.Kind, err)
	}
	if !by.owns(found) {
		return nil
	}
	uid := found.UID
	if err := client.IgnoreNotFound(m.Delete(ctx, found, client.Preconditions{UID: &uid})); err != nil {
		return fmt.Errorf("%s: %w", kind.Kind, err)
	}
	return nil
}

// state is what a Deployment says about its resource.
func (m *maker) state(deployment *appsv1.Deployment) metav1.Condition {
	waiting := metav1.Condition{Status: metav1.ConditionFalse, Reason: "Starting", Message: "The " + m.what + " is starting"}
	if deployment.Status.ObservedGeneration < deployment.Generation || deployment.Status.UpdatedReplicas < 1 {
		return waiting
	}
	running := metav1.Condition{Status: metav1.ConditionTrue, Reason: "Running", Message: "The " + m.what + " is running"}
	available := deployment.Status.AvailableReplicas > 0
	stuck := slices.ContainsFunc(deployment.Status.Conditions, func(one appsv1.DeploymentCondition) bool {
		return one.Type == appsv1.DeploymentProgressing && one.Status == corev1.ConditionFalse
	})
	switch {
	case available && stuck:
		running.Message += " as it was before: its new pods do not start; see their events and log"
		return running
	case available:
		return running
	case stuck:
		waiting.Reason, waiting.Message = "NotStarting", "The "+m.what+" does not start; see the events and the log of its pod"
	}
	return waiting
}

// report changes the conditions alone: the rest of the status is of what runs.
func (m *maker) report(ctx context.Context, object *unstructured.Unstructured, condition metav1.Condition) error {
	condition.Type, condition.ObservedGeneration = "Ready", object.GetGeneration()
	status, _, err := unstructured.NestedMap(object.Object, "status")
	if err != nil {
		return err
	}
	if status == nil {
		status = map[string]any{}
	}
	var before struct {
		Conditions []metav1.Condition `json:"conditions"`
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(map[string]any{"conditions": status["conditions"]}, &before); err != nil {
		return err
	}
	after := before
	after.Conditions = append([]metav1.Condition(nil), before.Conditions...)
	meta.SetStatusCondition(&after.Conditions, condition)
	if equality.Semantic.DeepEqual(before, after) {
		return nil
	}
	said, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&after)
	if err != nil {
		return err
	}
	status["conditions"] = said["conditions"]
	changed := object.DeepCopy()
	changed.Object["status"] = status
	err = m.Status().Update(ctx, changed)
	// Somebody changed or removed it since, which is about to be looked at.
	if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
