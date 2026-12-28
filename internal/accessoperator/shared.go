package accessoperator

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"strings"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// What brokers and gateways have in common: both are pods of the same image behind a
// Service, with their settings in the environment.

const (
	port = 8080
	// user is that of the image.
	user = int64(65532)
)

// Those of the Gateway API, whose Gateway is not an AccessGateway.
var (
	listenerKind = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "Gateway"}
	routeKind    = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "HTTPRoute"}
	routeKinds   = []schema.GroupVersionKind{routeKind, listenerKind}
)

func kind(version, name string) metav1.TypeMeta {
	return metav1.TypeMeta{APIVersion: version, Kind: name}
}

func named(namespace, name string, selector map[string]string) metav1.ObjectMeta {
	labels := maps.Clone(selector)
	labels["app.kubernetes.io/managed-by"] = fieldOwner
	return metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels}
}

// roleBinding gives a Role or ClusterRole to a service account.
func roleBinding(named metav1.ObjectMeta, kindOf, role string, account client.ObjectKey) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		TypeMeta: kind("rbac.authorization.k8s.io/v1", "RoleBinding"), ObjectMeta: named,
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: kindOf, Name: role},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: account.Name, Namespace: account.Namespace}},
	}
}

// setting is one that the process reads from its environment.
type setting struct{ name, value string }

// given is a setting before it is encoded, which is left out if the resource does not
// have it. A text stays as it is, and anything else becomes JSON.
type given struct {
	name  string
	set   bool
	value any
}

func encode(all []given) ([]setting, error) {
	var made []setting
	for _, one := range all {
		if !one.set {
			continue
		}
		if text, is := one.value.(string); is {
			made = append(made, setting{one.name, text})
			continue
		}
		text, err := json.Marshal(one.value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", one.name, err)
		}
		made = append(made, setting{one.name, string(text)})
	}
	return made, nil
}

func environment(settings []setting) []corev1.EnvVar {
	var made []corev1.EnvVar
	for _, one := range settings {
		// Kubernetes would expand a $(NAME) in a value.
		made = append(made, corev1.EnvVar{Name: one.name, Value: strings.ReplaceAll(one.value, "$", "$$")})
	}
	return made
}

func listens() corev1.ProbeHandler {
	return corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromString("http")}}
}

func health() corev1.ProbeHandler {
	return corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/health", Port: intstr.FromString("http")}}
}

func podSecurity() *corev1.PodSecurityContext {
	yes, account := true, user
	return &corev1.PodSecurityContext{
		RunAsNonRoot: &yes, RunAsUser: &account, RunAsGroup: &account, FSGroup: &account, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

func containerSecurity() *corev1.SecurityContext {
	yes, no := true, false
	return &corev1.SecurityContext{AllowPrivilegeEscalation: &no, ReadOnlyRootFilesystem: &yes, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}}
}

func serviceAccount(named metav1.ObjectMeta, account ServiceAccount) *corev1.ServiceAccount {
	named.Annotations = account.Annotations
	return &corev1.ServiceAccount{TypeMeta: kind("v1", "ServiceAccount"), ObjectMeta: named}
}

func service(named metav1.ObjectMeta, selector map[string]string) *corev1.Service {
	return &corev1.Service{TypeMeta: kind("v1", "Service"), ObjectMeta: named, Spec: corev1.ServiceSpec{
		Selector: selector, Ports: []corev1.ServicePort{{Name: "http", Protocol: corev1.ProtocolTCP, Port: port, TargetPort: intstr.FromString("http")}},
	}}
}

// objects lead an address to the Service called as they are, and end a request after
// longest. The address is one that checkAddress took.
func (r Route) objects(named metav1.ObjectMeta, address, longest string) []client.Object {
	hostname := ""
	if at, err := url.Parse(address); err == nil {
		hostname = at.Hostname()
	}
	listener := custom(listenerKind, named, map[string]any{
		"gatewayClassName": r.GatewayClassName,
		"listeners": []any{map[string]any{
			"name": "https", "protocol": "HTTPS", "port": int64(443), "hostname": hostname,
			"tls":           map[string]any{"mode": "Terminate", "certificateRefs": []any{map[string]any{"name": named.Name + "-tls"}}},
			"allowedRoutes": map[string]any{"namespaces": map[string]any{"from": "Same"}},
		}},
	})
	if len(r.Annotations) > 0 {
		listener.SetAnnotations(r.Annotations)
	}
	return []client.Object{listener, custom(routeKind, named, map[string]any{
		"parentRefs": []any{map[string]any{"name": named.Name, "sectionName": "https"}},
		"hostnames":  []any{hostname},
		"rules": []any{map[string]any{
			"backendRefs": []any{map[string]any{"name": named.Name, "port": int64(port)}},
			// Some gateways end a request after 15 seconds by themselves.
			"timeouts": map[string]any{"request": longest},
		}},
	})}
}

func custom(kind schema.GroupVersionKind, named metav1.ObjectMeta, spec map[string]any) *unstructured.Unstructured {
	made := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	made.SetGroupVersionKind(kind)
	made.SetName(named.Name)
	made.SetNamespace(named.Namespace)
	made.SetLabels(named.Labels)
	return made
}
