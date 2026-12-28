package accessoperator

import (
	"context"
	"errors"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// platform is where a gateway runs. Its service account and its rights are the same
// on each.
type platform interface {
	// field is the one of the spec that asks for it.
	field() string
	wanted(spec *GatewaySpec) bool
	// validate names each field that would not work there.
	validate(g *AccessGateway) error
	// account is what the service account of the gateway has there.
	account(g *AccessGateway) ServiceAccount
	// bring makes the gateway run there, and is how it is.
	bring(ctx context.Context, m *maker, object *unstructured.Unstructured, r running) (metav1.Condition, error)
	// stop ends a gateway that may not run any more, if there is one.
	stop(ctx context.Context, m *maker, object *unstructured.Unstructured) error
}

// running is what a gateway needs to run.
type running struct {
	gateway *AccessGateway
	broker  brokerAt
	image   string
}

var platforms = []platform{pods{}, worker{}}

func (s *GatewaySpec) platform() (platform, error) {
	var found []platform
	var fields []string
	for _, one := range platforms {
		fields = append(fields, "spec."+one.field())
		if one.wanted(s) {
			found = append(found, one)
		}
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("say where the gateway runs with exactly one of %v", fields)
	}
	return found[0], nil
}

// pods run a gateway in its own namespace.
type pods struct{}

func (pods) field() string                           { return "kubernetes" }
func (pods) wanted(s *GatewaySpec) bool              { return s.Kubernetes != nil }
func (pods) account(g *AccessGateway) ServiceAccount { return g.Spec.Kubernetes.ServiceAccount }

func (pods) validate(g *AccessGateway) error {
	k := g.Spec.Kubernetes
	errs := []error{checkAddress("spec.address", g.Spec.Address, k.Route != nil)}
	if k.Replicas != nil && *k.Replicas < 1 {
		errs = append(errs, fmt.Errorf("spec.kubernetes.replicas is %d and not at least 1", *k.Replicas))
	}
	if k.Route != nil && k.Route.GatewayClassName == "" {
		errs = append(errs, errors.New("spec.kubernetes.route.gatewayClassName is empty"))
	}
	return errors.Join(errs...)
}

func (pods) bring(ctx context.Context, m *maker, object *unstructured.Unstructured, r running) (metav1.Condition, error) {
	g := r.gateway
	if there := atCloudflare(object); there != "" {
		return metav1.Condition{}, errRefused{fmt.Errorf("spec.kubernetes: the gateway still runs at Cloudflare, as the Worker %s; delete the AccessGateway and make it again to move it", there)}
	}
	settings, err := g.settings(r.broker)
	if err != nil {
		return metav1.Condition{}, errRefused{err}
	}
	k := g.Spec.Kubernetes
	replicas := int32(2)
	if k.Replicas != nil {
		replicas = *k.Replicas
	}
	made := workload{name: client.ObjectKey{Namespace: g.Namespace, Name: called(g.Name)}}
	made.objects = []client.Object{service(g.named(), g.selector())}
	if replicas > 1 {
		made.objects = append(made.objects, g.disruptions())
	} else {
		made.unwanted = append(made.unwanted, disruptionsKind)
	}
	made.objects = append(made.objects, g.deployment(r, replicas, settings))
	if k.Route != nil {
		// A stream goes on for as long as it has something to say: zero is without an end.
		made.objects = append(made.objects, k.Route.objects(g.named(), g.Spec.Address, "0s")...)
	} else {
		made.unwanted = append(made.unwanted, routeKinds...)
	}
	return m.run(ctx, object, made)
}

// stop leaves everything but the pods, so that the address stays what it was.
func (pods) stop(ctx context.Context, m *maker, object *unstructured.Unstructured) error {
	var deployment appsv1.Deployment
	if err := m.direct.Get(ctx, client.ObjectKey{Namespace: object.GetNamespace(), Name: called(object.GetName())}, &deployment); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !m.controlledBy(object).owns(&deployment) || (deployment.Spec.Replicas != nil && *deployment.Spec.Replicas == 0) {
		return nil
	}
	return client.IgnoreNotFound(m.Patch(ctx, &deployment, client.RawPatch(types.MergePatchType, []byte(`{"spec":{"replicas":0}}`)), client.FieldOwner(fieldOwner)))
}

var disruptionsKind = policyv1.SchemeGroupVersion.WithKind("PodDisruptionBudget")

func (g *AccessGateway) selector() map[string]string {
	return map[string]string{"app.kubernetes.io/name": "telltale-access-gateway", "app.kubernetes.io/instance": g.Name}
}

func (g *AccessGateway) named() metav1.ObjectMeta {
	return named(g.Namespace, called(g.Name), g.selector())
}

// disruptions let a node be emptied one pod at a time, and never wait for a pod that
// does not work.
func (g *AccessGateway) disruptions() client.Object {
	one, always := intstr.FromInt32(1), policyv1.AlwaysAllow
	return &policyv1.PodDisruptionBudget{TypeMeta: kind("policy/v1", "PodDisruptionBudget"), ObjectMeta: g.named(), Spec: policyv1.PodDisruptionBudgetSpec{
		MaxUnavailable: &one, Selector: &metav1.LabelSelector{MatchLabels: g.selector()}, UnhealthyPodEvictionPolicy: &always,
	}}
}

func (g *AccessGateway) deployment(r running, replicas int32, settings []setting) *appsv1.Deployment {
	none, one := intstr.FromInt32(0), intstr.FromInt32(1)
	return &appsv1.Deployment{TypeMeta: kind("apps/v1", "Deployment"), ObjectMeta: g.named(), Spec: appsv1.DeploymentSpec{
		Replicas: &replicas,
		Strategy: appsv1.DeploymentStrategy{Type: appsv1.RollingUpdateDeploymentStrategyType, RollingUpdate: &appsv1.RollingUpdateDeployment{MaxUnavailable: &none, MaxSurge: &one}},
		Selector: &metav1.LabelSelector{MatchLabels: g.selector()},
		Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: g.selector()}, Spec: g.pod(r, settings)},
	}}
}

func (g *AccessGateway) pod(r running, settings []setting) corev1.PodSpec {
	yes := true
	// How long the streams that are open have to end, which is what a node that is emptied
	// waits at most in many clusters.
	grace := int64(600)
	volumes, mounts := g.volumes(r.broker)
	return corev1.PodSpec{
		ServiceAccountName: called(g.Name), AutomountServiceAccountToken: &yes,
		SecurityContext:               podSecurity(),
		TerminationGracePeriodSeconds: &grace,
		// One node has to be enough for a small cluster, so this is a wish.
		TopologySpreadConstraints: []corev1.TopologySpreadConstraint{{
			MaxSkew: 1, TopologyKey: corev1.LabelHostname, WhenUnsatisfiable: corev1.ScheduleAnyway,
			LabelSelector: &metav1.LabelSelector{MatchLabels: g.selector()}, MatchLabelKeys: []string{appsv1.DefaultDeploymentUniqueLabelKey},
		}},
		Containers: []corev1.Container{{
			Name: "gateway", Image: r.image, Args: []string{"access", "gateway", "serve"}, Env: environment(settings),
			Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: port, Protocol: corev1.ProtocolTCP}},
			// /health is that the policies were read once.
			ReadinessProbe: &corev1.Probe{ProbeHandler: health(), PeriodSeconds: 5, TimeoutSeconds: 5},
			LivenessProbe:  &corev1.Probe{ProbeHandler: listens()},
			// Requests come until every node knows that the pod is going.
			Lifecycle: &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{Sleep: &corev1.SleepAction{Seconds: 5}}},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("128Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")},
			},
			SecurityContext: containerSecurity(),
			VolumeMounts:    mounts,
		}},
		Volumes: volumes,
	}
}

// volumes are a token for the broker, and the authorities of the vault if it has some.
// The kubelet reads the ConfigMap, and not the operator.
func (g *AccessGateway) volumes(of brokerAt) ([]corev1.Volume, []corev1.VolumeMount) {
	mode, hour := int32(0o440), int64(3600)
	volumes := []corev1.Volume{{Name: "identity", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
		DefaultMode: &mode,
		Sources:     []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Audience: of.address, ExpirationSeconds: &hour, Path: "broker"}}},
	}}}}
	mounts := []corev1.VolumeMount{{Name: "identity", MountPath: identityDir, ReadOnly: true}}
	if g.Spec.Vault != nil && g.Spec.Vault.CAConfigMap != nil {
		ca := g.Spec.Vault.CAConfigMap
		volumes = append(volumes, corev1.Volume{Name: "vault-ca", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: ca.Name}, Items: []corev1.KeyToPath{{Key: ca.Key, Path: "ca.crt"}}, DefaultMode: &mode,
		}}})
		mounts = append(mounts, corev1.VolumeMount{Name: "vault-ca", MountPath: caDir, ReadOnly: true})
	}
	return volumes, mounts
}
