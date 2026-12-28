package accessoperator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The marks of a RoleBinding in the namespace of a broker, which can't have a gateway of
// another namespace as its owner.
const (
	gatewayUID  = "telltale.flanksource.com/access-gateway-uid"
	gatewayName = "telltale.flanksource.com/access-gateway"
)

var bindingKind = rbacv1.SchemeGroupVersion.WithKind("RoleBinding")

// marked objects say which gateway they are of, by its UID and by its namespace and name.
type marked struct{ gateway *unstructured.Unstructured }

func (m marked) owns(found metav1.Object) bool {
	return found.GetLabels()[gatewayUID] == string(m.gateway.GetUID()) && found.GetAnnotations()[gatewayName] == client.ObjectKeyFromObject(m.gateway).String()
}

func (m marked) sign(one metav1.Object) error {
	labels, annotations := one.GetLabels(), one.GetAnnotations()
	if labels == nil {
		labels = map[string]string{}
	}
	if annotations == nil {
		annotations = map[string]string{}
	}
	labels[gatewayUID] = string(m.gateway.GetUID())
	annotations[gatewayName] = client.ObjectKeyFromObject(m.gateway).String()
	one.SetLabels(labels)
	one.SetAnnotations(annotations)
	return nil
}

// ofBinding is the gateway to look at when its RoleBinding changes.
func ofBinding(_ context.Context, binding client.Object) []ctrl.Request {
	namespace, name, is := strings.Cut(binding.GetAnnotations()[gatewayName], "/")
	if !is {
		return nil
	}
	return []ctrl.Request{{NamespacedName: client.ObjectKey{Namespace: namespace, Name: name}}}
}

// bindingOf is the RoleBinding of a gateway in the namespace of its broker.
func bindingOf(gateway *unstructured.Unstructured, broker string) client.ObjectKey {
	const end = "-access-gateway"
	name := gateway.GetNamespace() + "-" + gateway.GetName()
	if len(name)+len(end) > maxName {
		sum := sha256.Sum256([]byte(client.ObjectKeyFromObject(gateway).String()))
		hash := "-" + hex.EncodeToString(sum[:5])
		name = name[:maxName-len(end)-len(hash)] + hash
	}
	return client.ObjectKey{Namespace: broker, Name: name + end}
}

// unbind removes every RoleBinding to policies that is this gateway's, but for the one to
// keep, and is whether that one is there. It asks the API server and not the cache, which
// may not have one yet that was just made.
func (o *gateways) unbind(ctx context.Context, object *unstructured.Unstructured, keep client.ObjectKey) (bool, error) {
	namespaces, by, kept := o.namespaces, marked{object}, false
	if len(namespaces) == 0 {
		namespaces = []string{metav1.NamespaceAll}
	}
	for _, namespace := range namespaces {
		found := &metav1.PartialObjectMetadataList{}
		found.SetGroupVersionKind(schema.GroupVersionKind{Group: bindingKind.Group, Version: bindingKind.Version, Kind: bindingKind.Kind + "List"})
		err := o.direct.List(ctx, found, client.InNamespace(namespace), client.MatchingLabels{gatewayUID: string(object.GetUID())})
		if apierrors.IsForbidden(err) {
			if err = o.without(ctx, namespace, err); err == nil {
				continue
			}
		}
		if err != nil {
			return false, fmt.Errorf("RoleBinding: %w", err)
		}
		for i := range found.Items {
			name := client.ObjectKeyFromObject(&found.Items[i])
			if name == keep {
				kept = by.owns(&found.Items[i])
				continue
			}
			if err := o.remove(ctx, by, bindingKind, name); err != nil {
				return false, err
			}
		}
	}
	return kept, nil
}

// without is nothing if a namespace that the operator may not look into has no broker.
// The rights of an operator for some namespaces go with each of these, so this is how a
// removed namespace looks, and no gateway may wait for that. While there is a broker, its
// policies are there too, and it is a mistake in the rights of the operator.
func (o *gateways) without(ctx context.Context, namespace string, forbidden error) error {
	if namespace == metav1.NamespaceAll {
		return forbidden
	}
	brokers, err := o.brokersIn(ctx, namespace)
	if err != nil {
		return err
	}
	if len(brokers) > 0 {
		return forbidden
	}
	ctrl.LoggerFrom(ctx).Info("a namespace is passed over, which has no broker and gives the operator no rights", "namespace", namespace)
	return nil
}

func (o *gateways) brokersIn(ctx context.Context, namespace string) ([]unstructured.Unstructured, error) {
	found := &unstructured.UnstructuredList{}
	found.SetGroupVersionKind(brokerKind)
	if err := o.List(ctx, found, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	return found.Items, nil
}
