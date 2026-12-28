package accessoperator

import (
	"context"
	"errors"
	"fmt"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// finalizer keeps a gateway until its right to the policies of its broker is gone, which
// no owner reference can take away in another namespace.
const finalizer = "telltale.flanksource.com/access-gateway"

// gateways looks after the AccessGateway resources.
type gateways struct {
	maker
	image      string
	namespaces []string
	// role and policiesRole are ClusterRoles that the operator may bind, and nothing more.
	role, policiesRole string
}

// brokerAt is what a gateway has to know of its broker.
type brokerAt struct{ namespace, address string }

func (o *gateways) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	object := empty(accessGatewayKind)
	if err := o.Get(ctx, request.NamespacedName, object); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if object.GetDeletionTimestamp() != nil {
		return o.end(ctx, object)
	}
	condition, err := o.bring(ctx, object)
	result, err := o.finish(ctx, object, condition, err)
	if goes(object) {
		result.RequeueAfter = min(result.RequeueAfter, leaving)
	}
	return result, err
}

// end takes the right to the policies away, and lets the resource go. Everything else
// goes with it by its owner.
func (o *gateways) end(ctx context.Context, object *unstructured.Unstructured) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(object, finalizer) {
		return ctrl.Result{}, nil
	}
	if there := atCloudflare(object); there != "" && object.GetAnnotations()[Leave] != "true" {
		// Its publisher is told by the deletion, and needs its rights until it is done.
		message := "The Worker " + there + " is being deleted at Cloudflare"
		if problem, _, _ := unstructured.NestedString(object.Object, "status", "cloudflare", "problem"); problem != "" {
			message = "The Worker " + there + " could not be deleted at Cloudflare: " + problem + ". To let the resource go and delete the rest by hand, annotate it with " + Leave + "=true"
		}
		return o.finish(ctx, object, metav1.Condition{Status: metav1.ConditionFalse, Reason: "Ending", Message: message}, nil)
	}
	if _, err := o.unbind(ctx, object, client.ObjectKey{}); err != nil {
		return o.finish(ctx, object, metav1.Condition{}, fmt.Errorf("take the right to the policies away: %w", err))
	}
	controllerutil.RemoveFinalizer(object, finalizer)
	err := client.IgnoreNotFound(o.Update(ctx, object))
	if apierrors.IsConflict(err) {
		return o.finish(ctx, object, metav1.Condition{}, err)
	}
	return ctrl.Result{}, err
}

// bring makes a gateway what its resource says, and is how it is.
//
// The consent of the broker comes first, and is asked of a spec that has mistakes too:
// otherwise a mistake would keep a gateway that the broker no longer wants. A gateway
// without consent loses its rights and its pods. The right to the policies alone would not
// do, since a pod goes on with the policies that it has read. A gateway that only has
// a mistake goes on as it was.
func (o *gateways) bring(ctx context.Context, object *unstructured.Unstructured) (metav1.Condition, error) {
	var none metav1.Condition
	broker, err := o.consent(ctx, object)
	if refused := (errRefused{}); errors.As(err, &refused) {
		if _, failed := o.unbind(ctx, object, client.ObjectKey{}); failed != nil {
			return none, fmt.Errorf("take the right to the policies away, since %v: %w", err, failed)
		}
		return none, o.stop(ctx, object, err)
	}
	if err != nil {
		return none, err
	}
	binding := bindingOf(object, broker.namespace)
	bound, err := o.unbind(ctx, object, binding)
	if err != nil {
		return none, err
	}
	gateway, err := decodeGateway(object)
	err = errors.Join(err, checkAddress("spec.brokerRef: the AccessBroker's spec.address", broker.address, false))
	if err != nil {
		if bound {
			return none, errRefused{err}
		}
		// What runs is of another broker, which was not asked now.
		return none, o.stop(ctx, object, errRefused{err})
	}
	if controllerutil.AddFinalizer(object, finalizer) {
		if err := o.Update(ctx, object); err != nil {
			return none, err
		}
	}
	return o.make(ctx, object, running{gateway: gateway, broker: broker, image: o.image}, binding)
}

func (o *gateways) make(ctx context.Context, object *unstructured.Unstructured, r running, binding client.ObjectKey) (metav1.Condition, error) {
	var none metav1.Condition
	on, err := r.gateway.Spec.platform()
	if err != nil {
		return none, errRefused{err}
	}
	// The account comes first: one that is of somebody else must not get the rights.
	by := o.controlledBy(object)
	if err := o.apply(ctx, by, serviceAccount(r.gateway.named(), on.account(r.gateway))); err != nil {
		return none, err
	}
	account := client.ObjectKey{Namespace: r.gateway.Namespace, Name: called(r.gateway.Name)}
	own := r.gateway.named()
	own.Name = connectionsBinding(client.ObjectKeyFromObject(object)).Name
	if err := o.apply(ctx, by, roleBinding(own, "ClusterRole", o.role, account)); err != nil {
		return none, err
	}
	policies := r.gateway.named()
	policies.Namespace, policies.Name = binding.Namespace, binding.Name
	if err := o.apply(ctx, marked{object}, roleBinding(policies, "ClusterRole", o.policiesRole, account)); err != nil {
		return none, err
	}
	return on.bring(ctx, &o.maker, object, r)
}

// connectionsBinding is what a gateway has in its own namespace.
func connectionsBinding(gateway client.ObjectKey) client.ObjectKey {
	return client.ObjectKey{Namespace: gateway.Namespace, Name: called(gateway.Name) + "-connections"}
}

// stop takes the right to read Secrets away and ends the pods of a gateway, and is why.
// The right goes first, but for one at Cloudflare, since pods that are told to end still go on for a while, and a
// broker may have come to their namespace.
func (o *gateways) stop(ctx context.Context, object *unstructured.Unstructured, why error) error {
	if err := (worker{}).stop(ctx, &o.maker, object); err != nil {
		return fmt.Errorf("stop the gateway, since %v: %w", why, err)
	}
	if goes(object) {
		return why
	}
	if err := o.remove(ctx, o.controlledBy(object), bindingKind, connectionsBinding(client.ObjectKeyFromObject(object))); err != nil {
		return fmt.Errorf("stop the gateway, since %v: %w", why, err)
	}
	for _, one := range platforms {
		if err := one.stop(ctx, &o.maker, object); err != nil {
			return fmt.Errorf("stop the gateway, since %v: %w", why, err)
		}
	}
	return why
}

// consent is the broker that a gateway names, if that broker names the gateway too, by its
// address and its namespace, and no broker is where the gateway could read its Secrets. It
// does not say what the broker has instead, nor which of both is wrong: that is for whoever
// looks after the broker.
func (o *gateways) consent(ctx context.Context, object *unstructured.Unstructured) (brokerAt, error) {
	var none brokerAt
	refuse := func(format string, values ...any) (brokerAt, error) {
		return none, errRefused{fmt.Errorf(format, values...)}
	}
	address, _, wrong := unstructured.NestedString(object.Object, "spec", "address")
	name, err := brokerOf(object)
	if err := errors.Join(wrong, err); err != nil {
		return none, errRefused{err}
	}
	if name.Name == "" {
		return refuse("spec.brokerRef.name is empty")
	}
	if err := checkBrokerNamespace(object.GetNamespace(), name.Namespace); err != nil {
		return none, errRefused{err}
	}
	beside, err := o.brokersIn(ctx, object.GetNamespace())
	if err != nil {
		return none, err
	}
	if len(beside) > 0 {
		return refuse("metadata.namespace: %s has the AccessBroker %s: %s", object.GetNamespace(), beside[0].GetName(), apart)
	}
	if len(o.namespaces) > 0 && !slices.Contains(o.namespaces, name.Namespace) {
		return refuse("spec.brokerRef.namespace: this operator does not look after brokers in %s", name.Namespace)
	}
	broker := empty(brokerKind)
	err = o.Get(ctx, name, broker)
	if apierrors.IsNotFound(err) || (err == nil && broker.GetDeletionTimestamp() != nil) {
		return refuse("spec.brokerRef: there is no AccessBroker %s in %s", name.Name, name.Namespace)
	}
	if err != nil {
		return none, err
	}
	accepted, _, wrong := unstructured.NestedString(broker.Object, "spec", "accessGateway")
	from, _, wrongFrom := unstructured.NestedString(broker.Object, "spec", "accessGatewayNamespace")
	at, _, err := unstructured.NestedString(broker.Object, "spec", "address")
	if err := errors.Join(wrong, wrongFrom, err); err != nil {
		return none, errRefused{err}
	}
	if address == "" || accepted != address || from != object.GetNamespace() {
		return refuse("spec.address: the AccessBroker %s in %s does not accept this gateway; set its spec.accessGateway to %q and its spec.accessGatewayNamespace to %q", name.Name, name.Namespace, address, object.GetNamespace())
	}
	return brokerAt{namespace: name.Namespace, address: at}, nil
}

// brokerOf is the broker that a gateway names, also if the rest of its spec is wrong.
func brokerOf(object *unstructured.Unstructured) (client.ObjectKey, error) {
	name, _, wrong := unstructured.NestedString(object.Object, "spec", "brokerRef", "name")
	namespace, _, err := unstructured.NestedString(object.Object, "spec", "brokerRef", "namespace")
	return client.ObjectKey{Namespace: namespace, Name: name}, errors.Join(wrong, err)
}

// ofBroker are the gateways to look at when a broker changes: those that name it, and those
// in its namespace.
func (o *gateways) ofBroker(ctx context.Context, broker client.Object) []ctrl.Request {
	all := &unstructured.UnstructuredList{}
	all.SetGroupVersionKind(accessGatewayKind)
	if err := o.List(ctx, all); err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "the gateways of a broker are not looked at until they change", "broker", client.ObjectKeyFromObject(broker))
		return nil
	}
	var made []ctrl.Request
	for i := range all.Items {
		name, err := brokerOf(&all.Items[i])
		if all.Items[i].GetNamespace() == broker.GetNamespace() || (err == nil && name == client.ObjectKeyFromObject(broker)) {
			made = append(made, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&all.Items[i])})
		}
	}
	return made
}
