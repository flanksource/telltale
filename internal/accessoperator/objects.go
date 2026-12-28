package accessoperator

import (
	"errors"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

// objects are what a broker needs, all with its name, in the order to make them.
func (b *AccessBroker) objects(image, clustersRole string) ([]client.Object, error) {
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
	account := client.ObjectKey{Namespace: b.Namespace, Name: b.Name}
	made := []client.Object{
		serviceAccount(b.named(), b.Spec.ServiceAccount),
		&rbacv1.Role{TypeMeta: kind("rbac.authorization.k8s.io/v1", "Role"), ObjectMeta: b.named(), Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{policy.Group}, Resources: []string{access.Plural, vaultpolicy.Plural}, Verbs: []string{"get", "list", "watch"}},
			{APIGroups: []string{policy.Group}, Resources: []string{access.Plural + "/status", vaultpolicy.Plural + "/status"}, Verbs: []string{"update"}},
		}},
		roleBinding(b.named(), "Role", b.Name, account),
	}
	if len(b.Spec.Clusters) > 0 {
		if clustersRole == "" {
			return nil, errors.New("spec.clusters: the operator has no role to let a broker read Connections with; start it with --broker-clusters-role")
		}
		made = append(made, roleBinding(named(b.Namespace, b.clustersBinding().Name, b.selector()), "ClusterRole", clustersRole, account))
	}
	made = append(made, claim, service(b.named(), b.selector()), b.deployment(image, settings))
	if b.Spec.Route != nil {
		made = append(made, b.Spec.Route.objects(b.named(), b.Spec.Address, "60s")...)
	}
	return made, nil
}

// clustersBinding lets a broker with clusters read Connections, and the ConfigMaps that
// these may name.
func (b *AccessBroker) clustersBinding() client.ObjectKey {
	return client.ObjectKey{Namespace: b.Namespace, Name: b.Name + "-clusters"}
}

func (b *AccessBroker) selector() map[string]string {
	return map[string]string{"app.kubernetes.io/name": "telltale-access-broker", "app.kubernetes.io/instance": b.Name}
}

func (b *AccessBroker) named() metav1.ObjectMeta { return named(b.Namespace, b.Name, b.selector()) }

func (b *AccessBroker) deployment(image string, settings []setting) *appsv1.Deployment {
	replicas, mode := int32(1), int32(0o440)
	return &appsv1.Deployment{TypeMeta: kind("apps/v1", "Deployment"), ObjectMeta: b.named(), Spec: appsv1.DeploymentSpec{
		// The grants are in a SQLite file, which one process at a time may have.
		Replicas: &replicas, Strategy: appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType},
		Selector: &metav1.LabelSelector{MatchLabels: b.selector()},
		Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: b.selector()}, Spec: corev1.PodSpec{
			ServiceAccountName: b.Name,
			SecurityContext:    podSecurity(),
			Containers: []corev1.Container{{
				Name: "broker", Image: image, Args: []string{"access", "serve"}, Env: environment(settings),
				Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: port, Protocol: corev1.ProtocolTCP}},
				// /health needs the sign-in provider, which a broker that runs does not need
				// for workloads.
				StartupProbe:   &corev1.Probe{ProbeHandler: health(), PeriodSeconds: 5, TimeoutSeconds: 10, FailureThreshold: 60},
				ReadinessProbe: &corev1.Probe{ProbeHandler: listens()},
				LivenessProbe:  &corev1.Probe{ProbeHandler: listens()},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
					Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")},
				},
				SecurityContext: containerSecurity(),
				VolumeMounts:    []corev1.VolumeMount{{Name: "data", MountPath: "/data"}, {Name: "secrets", MountPath: "/secrets", ReadOnly: true}},
			}},
			Volumes: []corev1.Volume{
				{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: b.Name}}},
				{Name: "secrets", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: b.Spec.SecretName, DefaultMode: &mode}}},
			},
		}},
	}}
}
