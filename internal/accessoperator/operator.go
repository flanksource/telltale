package accessoperator

import (
	"context"
	"errors"
	"fmt"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

// Options are what an operator is made of.
type Options struct {
	Config *rest.Config
	// Image is what brokers and gateways run.
	Image string
	// Namespaces are the only ones that it looks after, or none for all.
	Namespaces []string
	// GatewayRole and GatewayPoliciesRole are the ClusterRoles that an access gateway
	// gets in its own namespace and in that of its broker. The operator may bind them, and
	// has none of their rights. Without both it only looks after brokers.
	GatewayRole, GatewayPoliciesRole string
	// BrokerClustersRole is the ClusterRole that a broker with clusters gets in its
	// namespace, in the same way. Without it, such a broker is refused.
	BrokerClustersRole string
	// Health is the address of /healthz and /readyz, or "0" for none.
	Health string
}

func (o Options) validate() error {
	var errs []error
	if o.Image == "" {
		errs = append(errs, errors.New("say which image the brokers run"))
	}
	if slices.Contains(o.Namespaces, "") {
		errs = append(errs, errors.New("a namespace is empty: name none to look after all"))
	}
	if (o.GatewayRole == "") != (o.GatewayPoliciesRole == "") {
		errs = append(errs, errors.New("the roles of access gateways go together: name both, or none to look after brokers alone"))
	}
	return errors.Join(errs...)
}

// Run looks after the AccessBroker and AccessGateway resources until ctx is done.
func Run(ctx context.Context, o Options) error {
	if err := o.validate(); err != nil {
		return err
	}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, rbacv1.AddToScheme, policyv1.AddToScheme, metav1.AddMetaToScheme} {
		if err := add(scheme); err != nil {
			return err
		}
	}
	// The resources come from the cache, which has all of them in the namespaces that the
	// operator may look into.
	options := ctrl.Options{Scheme: scheme, HealthProbeBindAddress: o.Health, Metrics: server.Options{BindAddress: "0"}, Client: client.Options{Cache: &client.CacheOptions{Unstructured: true}}}
	if len(o.Namespaces) > 0 {
		options.Cache.DefaultNamespaces = map[string]cache.Config{}
		for _, namespace := range o.Namespaces {
			options.Cache.DefaultNamespaces[namespace] = cache.Config{}
		}
	}
	manager, err := ctrl.NewManager(o.Config, options)
	if err != nil {
		return fmt.Errorf("reach Kubernetes: %w", err)
	}
	if err := errors.Join(manager.AddHealthzCheck("ping", healthz.Ping), manager.AddReadyzCheck("ping", healthz.Ping)); err != nil {
		return err
	}
	if err := followBrokers(manager, o); err != nil {
		return err
	}
	if o.GatewayRole == "" {
		ctrl.LoggerFrom(ctx).Info("AccessGateway resources are left alone: no --gateway-role")
	} else if err := followGateways(manager, o); err != nil {
		return err
	}
	return manager.Start(ctx)
}

func newMaker(manager manager.Manager, what string) maker {
	return maker{Client: manager.GetClient(), direct: manager.GetAPIReader(), scheme: manager.GetScheme(), what: what}
}

// controls has a controller called name look after a kind and what it makes.
func controls(manager manager.Manager, name string, kind schema.GroupVersionKind) *builder.Builder {
	// Tests run more than one in a process.
	anyName := true
	return ctrl.NewControllerManagedBy(manager).Named(name).For(empty(kind)).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}, builder.OnlyMetadata).
		Owns(&corev1.ServiceAccount{}, builder.OnlyMetadata).
		Owns(&rbacv1.RoleBinding{}, builder.OnlyMetadata).
		WithOptions(controller.Options{SkipNameValidation: &anyName})
}

func followBrokers(manager manager.Manager, o Options) error {
	return controls(manager, "accessbroker", brokerKind).
		Owns(&rbacv1.Role{}, builder.OnlyMetadata).
		Complete(&brokers{maker: newMaker(manager, "broker"), image: o.Image, clustersRole: o.BrokerClustersRole})
}

func followGateways(manager manager.Manager, o Options) error {
	made := &gateways{maker: newMaker(manager, "gateway"), image: o.Image, namespaces: o.Namespaces, role: o.GatewayRole, policiesRole: o.GatewayPoliciesRole}
	return controls(manager, "accessgateway", accessGatewayKind).
		Owns(&policyv1.PodDisruptionBudget{}, builder.OnlyMetadata).
		Watches(empty(brokerKind), handler.EnqueueRequestsFromMapFunc(made.ofBroker)).
		WatchesMetadata(&rbacv1.RoleBinding{}, handler.EnqueueRequestsFromMapFunc(ofBinding)).
		Complete(made)
}

func empty(kind schema.GroupVersionKind) *unstructured.Unstructured {
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(kind)
	return object
}

// brokers looks after the AccessBroker resources.
type brokers struct {
	maker
	image string
	// clustersRole is a ClusterRole that the operator may bind, and nothing more.
	clustersRole string
}

func (o *brokers) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	object := empty(brokerKind)
	if err := o.Get(ctx, request.NamespacedName, object); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if object.GetDeletionTimestamp() != nil {
		return ctrl.Result{}, nil
	}
	condition, err := o.bring(ctx, object)
	return o.finish(ctx, object, condition, err)
}

// bring makes a broker what its resource says, and is how it is.
func (o *brokers) bring(ctx context.Context, object *unstructured.Unstructured) (metav1.Condition, error) {
	broker, err := decode(object)
	if err != nil {
		return metav1.Condition{}, errRefused{err}
	}
	objects, err := broker.objects(o.image, o.clustersRole)
	if err != nil {
		return metav1.Condition{}, errRefused{err}
	}
	if len(broker.Spec.Clusters) == 0 {
		if err := o.remove(ctx, o.controlledBy(object), bindingKind, broker.clustersBinding()); err != nil {
			return metav1.Condition{}, err
		}
	}
	made := workload{name: client.ObjectKeyFromObject(object), objects: objects}
	if broker.Spec.Route == nil {
		made.unwanted = routeKinds
	}
	return o.run(ctx, object, made)
}
