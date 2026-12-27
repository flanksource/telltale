package accessoperator

import (
	"net/url"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

const (
	port = 8080
	// user is that of the image.
	user = int64(65532)
)

var (
	gatewayKind = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "Gateway"}
	routeKind   = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "HTTPRoute"}
)

// objects are what a broker needs, all with its name, in the order to make them.
func (b *AccessBroker) objects(image string) ([]client.Object, error) {
	size, err := b.Spec.Storage.size()
	if err != nil {
		return nil, err
	}
	settings, err := b.Spec.settings()
	if err != nil {
		return nil, err
	}
	claim := &corev1.PersistentVolumeClaim{TypeMeta: kind("v1", "PersistentVolumeClaim"), ObjectMeta: b.named(), Spec: corev1.PersistentVolumeClaimSpec{
		AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
		Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: size}},
	}}
	if class := b.Spec.Storage.ClassName; class != "" {
		claim.Spec.StorageClassName = &class
	}
	account := &corev1.ServiceAccount{TypeMeta: kind("v1", "ServiceAccount"), ObjectMeta: b.named()}
	account.Annotations = b.Spec.ServiceAccount.Annotations
	made := []client.Object{
		account,
		&rbacv1.Role{TypeMeta: kind("rbac.authorization.k8s.io/v1", "Role"), ObjectMeta: b.named(), Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{policy.Group}, Resources: []string{access.Plural, vaultpolicy.Plural}, Verbs: []string{"get", "list", "watch"}},
			{APIGroups: []string{policy.Group}, Resources: []string{access.Plural + "/status", vaultpolicy.Plural + "/status"}, Verbs: []string{"update"}},
		}},
		&rbacv1.RoleBinding{
			TypeMeta: kind("rbac.authorization.k8s.io/v1", "RoleBinding"), ObjectMeta: b.named(),
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: b.Name},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: b.Name, Namespace: b.Namespace}},
		},
		claim,
		&corev1.Service{TypeMeta: kind("v1", "Service"), ObjectMeta: b.named(), Spec: corev1.ServiceSpec{
			Selector: b.selector(), Ports: []corev1.ServicePort{{Name: "http", Protocol: corev1.ProtocolTCP, Port: port, TargetPort: intstr.FromString("http")}},
		}},
		b.deployment(image, settings),
	}
	if b.Spec.Route != nil {
		made = append(made, b.gateway(), b.route())
	}
	return made, nil
}

func kind(version, name string) metav1.TypeMeta {
	return metav1.TypeMeta{APIVersion: version, Kind: name}
}

func (b *AccessBroker) selector() map[string]string {
	return map[string]string{"app.kubernetes.io/name": "telltale-access-broker", "app.kubernetes.io/instance": b.Name}
}

func (b *AccessBroker) named() metav1.ObjectMeta {
	labels := b.selector()
	labels["app.kubernetes.io/managed-by"] = fieldOwner
	return metav1.ObjectMeta{Name: b.Name, Namespace: b.Namespace, Labels: labels}
}

func (b *AccessBroker) deployment(image string, settings []setting) *appsv1.Deployment {
	yes, no, replicas, account, mode := true, false, int32(1), user, int32(0o440)
	var environment []corev1.EnvVar
	for _, one := range settings {
		// Kubernetes would expand a $(NAME) in a value.
		environment = append(environment, corev1.EnvVar{Name: one.name, Value: strings.ReplaceAll(one.value, "$", "$$")})
	}
	listens := corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromString("http")}}
	return &appsv1.Deployment{TypeMeta: kind("apps/v1", "Deployment"), ObjectMeta: b.named(), Spec: appsv1.DeploymentSpec{
		// The grants are in a SQLite file, which one process at a time may have.
		Replicas: &replicas, Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
		Selector: &metav1.LabelSelector{MatchLabels: b.selector()},
		Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: b.selector()}, Spec: corev1.PodSpec{
			ServiceAccountName: b.Name,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot: &yes, RunAsUser: &account, RunAsGroup: &account, FSGroup: &account, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{{
				Name: "broker", Image: image, Args: []string{"access", "serve"}, Env: environment,
				Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: port, Protocol: corev1.ProtocolTCP}},
				// /health needs the sign-in provider, which a broker that runs does not need
				// for workloads.
				StartupProbe:   &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/health", Port: intstr.FromString("http")}}, PeriodSeconds: 5, TimeoutSeconds: 10, FailureThreshold: 60},
				ReadinessProbe: &corev1.Probe{ProbeHandler: listens},
				LivenessProbe:  &corev1.Probe{ProbeHandler: listens},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
					Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")},
				},
				SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &no, ReadOnlyRootFilesystem: &yes, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
				VolumeMounts:    []corev1.VolumeMount{{Name: "data", MountPath: "/data"}, {Name: "secrets", MountPath: "/secrets", ReadOnly: true}},
			}},
			Volumes: []corev1.Volume{
				{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: b.Name}}},
				{Name: "secrets", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: b.Spec.SecretName, DefaultMode: &mode}}},
			},
		}},
	}}
}

func (b *AccessBroker) hostname() string {
	at, err := url.Parse(b.Spec.Address)
	if err != nil {
		return ""
	}
	return at.Hostname()
}

func (b *AccessBroker) gateway() client.Object {
	made := b.unstructured(gatewayKind, map[string]any{
		"gatewayClassName": b.Spec.Route.GatewayClassName,
		"listeners": []any{map[string]any{
			"name": "https", "protocol": "HTTPS", "port": int64(443), "hostname": b.hostname(),
			"tls":           map[string]any{"mode": "Terminate", "certificateRefs": []any{map[string]any{"name": b.Name + "-tls"}}},
			"allowedRoutes": map[string]any{"namespaces": map[string]any{"from": "Same"}},
		}},
	})
	if len(b.Spec.Route.Annotations) > 0 {
		made.SetAnnotations(b.Spec.Route.Annotations)
	}
	return made
}

func (b *AccessBroker) route() client.Object {
	return b.unstructured(routeKind, map[string]any{
		"parentRefs": []any{map[string]any{"name": b.Name, "sectionName": "https"}},
		"hostnames":  []any{b.hostname()},
		"rules": []any{map[string]any{
			"backendRefs": []any{map[string]any{"name": b.Name, "port": int64(port)}},
			// Some gateways end a request after 15 seconds by themselves.
			"timeouts": map[string]any{"request": "60s"},
		}},
	})
}

func (b *AccessBroker) unstructured(kind schema.GroupVersionKind, spec map[string]any) *unstructured.Unstructured {
	made := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	made.SetGroupVersionKind(kind)
	named := b.named()
	made.SetName(named.Name)
	made.SetNamespace(named.Namespace)
	made.SetLabels(named.Labels)
	return made
}
