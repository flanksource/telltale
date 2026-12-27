package accessoperator

import (
	"context"
	"errors"
	"fmt"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

const (
	fieldOwner = "telltale-access-operator"
	// again is how often everything is applied without a change: the operator does not
	// watch gateways, which a cluster need not have.
	again = 10 * time.Minute
)

// Options are what an operator is made of.
type Options struct {
	Config *rest.Config
	// Image is what brokers run.
	Image string
	// Namespace is the only one that it looks after, or empty for all.
	Namespace string
	// Health is the address of /healthz and /readyz, or "0" for none.
	Health string
}

type operator struct {
	client.Client
	// direct reads what the cache does not have.
	direct client.Reader
	scheme *runtime.Scheme
	image  string
}

// Run looks after the AccessBroker resources until ctx is done.
func Run(ctx context.Context, o Options) error {
	if o.Image == "" {
		return errors.New("say which image the brokers run")
	}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, rbacv1.AddToScheme} {
		if err := add(scheme); err != nil {
			return err
		}
	}
	options := ctrl.Options{Scheme: scheme, HealthProbeBindAddress: o.Health, Metrics: server.Options{BindAddress: "0"}}
	if o.Namespace != "" {
		options.Cache.DefaultNamespaces = map[string]cache.Config{o.Namespace: {}}
	}
	manager, err := ctrl.NewManager(o.Config, options)
	if err != nil {
		return fmt.Errorf("reach Kubernetes: %w", err)
	}
	if err := errors.Join(manager.AddHealthzCheck("ping", healthz.Ping), manager.AddReadyzCheck("ping", healthz.Ping)); err != nil {
		return err
	}
	// Tests run more than one in a process.
	anyName := true
	err = ctrl.NewControllerManagedBy(manager).Named("accessbroker").For(empty()).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}, builder.OnlyMetadata).
		Owns(&corev1.ServiceAccount{}, builder.OnlyMetadata).
		Owns(&rbacv1.Role{}, builder.OnlyMetadata).
		Owns(&rbacv1.RoleBinding{}, builder.OnlyMetadata).
		WithOptions(controller.Options{SkipNameValidation: &anyName}).
		Complete(&operator{Client: manager.GetClient(), direct: manager.GetAPIReader(), scheme: scheme, image: o.Image})
	if err != nil {
		return err
	}
	return manager.Start(ctx)
}

func empty() *unstructured.Unstructured {
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(GroupVersionKind)
	return object
}

// errRefused is of a resource that has to change before trying again helps.
type errRefused struct{ error }

func (o *operator) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	object := empty()
	if err := o.Get(ctx, request.NamespacedName, object); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if object.GetDeletionTimestamp() != nil {
		return ctrl.Result{}, nil
	}
	condition, err := o.bring(ctx, object)
	if err != nil {
		condition = metav1.Condition{Status: metav1.ConditionFalse, Reason: "Failed", Message: err.Error()}
		if refused := (errRefused{}); errors.As(err, &refused) {
			condition.Reason, err = "Refused", nil
		}
	}
	return ctrl.Result{RequeueAfter: again}, errors.Join(err, o.report(ctx, object, condition))
}

// bring makes a broker what its resource says, and is how it is.
func (o *operator) bring(ctx context.Context, object *unstructured.Unstructured) (metav1.Condition, error) {
	var none metav1.Condition
	broker, err := decode(object)
	if err != nil {
		return none, errRefused{err}
	}
	objects, err := broker.objects(o.image)
	if err != nil {
		return none, errRefused{err}
	}
	for _, one := range objects {
		if err := o.apply(ctx, object, one); err != nil {
			return none, fmt.Errorf("%s: %w", one.GetObjectKind().GroupVersionKind().Kind, err)
		}
	}
	if broker.Spec.Route == nil {
		for _, kind := range []string{routeKind.Kind, gatewayKind.Kind} {
			if err := o.removeRoute(ctx, object, kind); err != nil {
				return none, fmt.Errorf("%s: %w", kind, err)
			}
		}
	}
	// What was just applied may not be in the cache yet.
	var deployment appsv1.Deployment
	if err := o.direct.Get(ctx, client.ObjectKeyFromObject(object), &deployment); err != nil {
		return none, err
	}
	return state(&deployment), nil
}

// apply makes one object. It never takes over one that is not this broker's. The
// volume is left without an owner, so that the record of the grants outlives the
// resource, and a broker that is made again finds it.
func (o *operator) apply(ctx context.Context, owner *unstructured.Unstructured, one client.Object) error {
	if _, volume := one.(*corev1.PersistentVolumeClaim); !volume {
		if _, err := o.owned(ctx, owner, one); err != nil {
			return err
		}
		if err := controllerutil.SetControllerReference(owner, one, o.scheme); err != nil {
			return err
		}
	}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(one)
	if err != nil {
		return err
	}
	delete(content, "status")
	return o.Apply(ctx, client.ApplyConfigurationFromUnstructured(&unstructured.Unstructured{Object: content}), client.FieldOwner(fieldOwner), client.ForceOwnership)
}

// owned is the object of that name as it is, or nil. It refuses one of somebody else.
func (o *operator) owned(ctx context.Context, owner *unstructured.Unstructured, one client.Object) (*metav1.PartialObjectMetadata, error) {
	found := &metav1.PartialObjectMetadata{}
	found.SetGroupVersionKind(one.GetObjectKind().GroupVersionKind())
	if err := o.direct.Get(ctx, client.ObjectKeyFromObject(one), found); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(found, owner) {
		return nil, fmt.Errorf("there is a %s that this broker did not make; remove it or choose another name", found.Name)
	}
	return found, nil
}

func (o *operator) removeRoute(ctx context.Context, owner *unstructured.Unstructured, kind string) error {
	one := &unstructured.Unstructured{}
	one.SetGroupVersionKind(gatewayKind.GroupVersion().WithKind(kind))
	one.SetName(owner.GetName())
	one.SetNamespace(owner.GetNamespace())
	found := &metav1.PartialObjectMetadata{}
	found.SetGroupVersionKind(one.GroupVersionKind())
	err := o.direct.Get(ctx, client.ObjectKeyFromObject(one), found)
	if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil || !metav1.IsControlledBy(found, owner) {
		return err
	}
	return client.IgnoreNotFound(o.Delete(ctx, one))
}

// state is what a Deployment says about its broker.
func state(deployment *appsv1.Deployment) metav1.Condition {
	waiting := metav1.Condition{Status: metav1.ConditionFalse, Reason: "Starting", Message: "The broker is starting"}
	if deployment.Status.ObservedGeneration < deployment.Generation || deployment.Status.UpdatedReplicas < 1 {
		return waiting
	}
	if deployment.Status.AvailableReplicas > 0 {
		return metav1.Condition{Status: metav1.ConditionTrue, Reason: "Running", Message: "The broker is running"}
	}
	for _, one := range deployment.Status.Conditions {
		if one.Type == appsv1.DeploymentProgressing && one.Status == corev1.ConditionFalse {
			waiting.Reason, waiting.Message = "NotStarting", "The broker does not start; see the events and the log of its pod"
		}
	}
	return waiting
}

func (o *operator) report(ctx context.Context, object *unstructured.Unstructured, condition metav1.Condition) error {
	condition.Type, condition.ObservedGeneration = "Ready", object.GetGeneration()
	var before struct {
		Conditions []metav1.Condition `json:"conditions"`
	}
	if status, ok := object.Object["status"].(map[string]any); ok {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(status, &before); err != nil {
			return err
		}
	}
	after := before
	after.Conditions = append([]metav1.Condition(nil), before.Conditions...)
	meta.SetStatusCondition(&after.Conditions, condition)
	if equality.Semantic.DeepEqual(before, after) {
		return nil
	}
	status, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&after)
	if err != nil {
		return err
	}
	changed := object.DeepCopy()
	changed.Object["status"] = status
	err = o.Status().Update(ctx, changed)
	// Somebody changed or removed it since, which is about to be looked at.
	if apierrors.IsConflict(err) || apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
