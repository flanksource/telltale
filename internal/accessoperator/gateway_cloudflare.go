package accessoperator

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// Leave is an annotation that lets a gateway go although what it has at Cloudflare
	// could not be deleted, such as when its API token no longer works.
	Leave = "telltale.flanksource.com/leave-at-cloudflare"
	// leaving is how long a publisher whose broker withdrew has to take its gateway down.
	// It keeps its rights for that time, since it needs the API token from its Connection.
	leaving = 2 * time.Minute

	workerDir = "/usr/local/lib/telltale/worker"
)

// Cloudflare is a gateway that a pod in this namespace publishes as a Worker.
type Cloudflare struct {
	AccountID string `json:"accountId" clicky:"required,title=Account,desc=The ID of the Cloudflare account"`
	Zone      string `json:"zone" clicky:"required,title=Zone,desc=The zone of the account that the address is in such as example.com"`
	// ConnectionRef is of type cloudflare. The Worker never gets its token.
	ConnectionRef  ConnectionRef  `json:"connectionRef" clicky:"required,title=Connection,desc=The Connection of this namespace with the API token that publishes the gateway"`
	SecretStore    string         `json:"secretStore" clicky:"required,title=Secrets Store,desc=The name of the Secrets Store of the account that gets the credentials"`
	Worker         string         `json:"worker,omitempty" clicky:"title=Worker,desc=The name of the Worker; made from the namespace and name of the gateway by default"`
	ServiceAccount ServiceAccount `json:"serviceAccount,omitempty" clicky:"title=Service account,desc=Who the pod that publishes is for the cluster and for clouds"`
}

// ConnectionRef names a Connection of the same namespace.
type ConnectionRef struct {
	Name string `json:"name" clicky:"required,title=Name,desc=The name of the Connection"`
}

// worker publishes a gateway at Cloudflare.
type worker struct{}

func (worker) field() string                           { return "cloudflare" }
func (worker) wanted(s *GatewaySpec) bool              { return s.Cloudflare != nil }
func (worker) account(g *AccessGateway) ServiceAccount { return g.Spec.Cloudflare.ServiceAccount }

var workerName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func (worker) validate(g *AccessGateway) error {
	c := g.Spec.Cloudflare
	errs := []error{checkAddress("spec.address", g.Spec.Address, true)}
	for _, one := range []struct{ field, value string }{{"accountId", c.AccountID}, {"zone", c.Zone}, {"connectionRef.name", c.ConnectionRef.Name}, {"secretStore", c.SecretStore}} {
		if one.value == "" {
			errs = append(errs, fmt.Errorf("spec.cloudflare.%s is empty", one.field))
		}
	}
	if at, err := url.Parse(g.Spec.Address); err == nil && c.Zone != "" && at.Hostname() != c.Zone && !strings.HasSuffix(at.Hostname(), "."+c.Zone) {
		errs = append(errs, fmt.Errorf("spec.address %q is not in spec.cloudflare.zone %s", g.Spec.Address, c.Zone))
	}
	if c.Worker != "" && !workerName.MatchString(c.Worker) {
		errs = append(errs, fmt.Errorf("spec.cloudflare.worker %q is not a name of up to 63 lowercase letters, digits and hyphens", c.Worker))
	}
	return errors.Join(errs...)
}

func (worker) bring(ctx context.Context, m *maker, object *unstructured.Unstructured, r running) (metav1.Condition, error) {
	var none metav1.Condition
	g := r.gateway
	settings, err := g.settings(r.broker)
	if err != nil {
		return none, errRefused{err}
	}
	c := g.Spec.Cloudflare
	name := c.Worker
	if name == "" {
		name = bindingOf(object, "").Name
	}
	settings = append(settings, setting{"CLOUDFLARE_ACCOUNT", c.AccountID}, setting{"CLOUDFLARE_ZONE", c.Zone},
		setting{"CLOUDFLARE_CONNECTION", c.ConnectionRef.Name}, setting{"CLOUDFLARE_STORE", c.SecretStore}, setting{"WORKER", name}, setting{"WORKER_DIR", workerDir})
	if withdrawn(object) != "" {
		if err := m.withdraw(ctx, object, nil); err != nil {
			return none, err
		}
	}
	deployment := g.deployment(r, 1, settings)
	// Two at once would undo each other's work.
	deployment.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	pod, grace := &deployment.Spec.Template.Spec, int64(30)
	pod.TerminationGracePeriodSeconds, pod.TopologySpreadConstraints = &grace, nil
	pod.Containers[0].Args, pod.Containers[0].Lifecycle = []string{"access", "gateway", "publish"}, nil
	condition, err := m.run(ctx, object, workload{
		name: client.ObjectKey{Namespace: g.Namespace, Name: called(g.Name)}, objects: []client.Object{deployment},
		unwanted: append([]schema.GroupVersionKind{disruptionsKind, corev1.SchemeGroupVersion.WithKind("Service")}, routeKinds...),
	})
	if problem, _, _ := unstructured.NestedString(object.Object, "status", "cloudflare", "problem"); err == nil && condition.Status != metav1.ConditionTrue && problem != "" {
		condition.Reason, condition.Message = "NotPublished", problem
	}
	return condition, err
}

// stop has the publisher take the gateway down, and ends its pod once that is done or
// has taken too long. What is left at Cloudflare then stays in the status.
func (worker) stop(ctx context.Context, m *maker, object *unstructured.Unstructured) error {
	if atCloudflare(object) == "" || withdrawn(object) != "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	return m.withdraw(ctx, object, &now)
}

// atCloudflare is the Worker that a gateway has there, or nothing.
func atCloudflare(object *unstructured.Unstructured) string {
	name, _, _ := unstructured.NestedString(object.Object, "status", "cloudflare", "worker")
	return name
}

func withdrawn(object *unstructured.Unstructured) string {
	since, _, _ := unstructured.NestedString(object.Object, "status", "withdrawn")
	return since
}

// goes is whether a publisher is taking its gateway down, and may take longer.
func goes(object *unstructured.Unstructured) bool {
	since, err := time.Parse(time.RFC3339, withdrawn(object))
	return atCloudflare(object) != "" && err == nil && time.Since(since) < leaving
}

// withdraw says since when a gateway has to be down, or that it does not. object is
// what is in the cluster then.
func (m *maker) withdraw(ctx context.Context, object *unstructured.Unstructured, since *string) error {
	if since == nil {
		unstructured.RemoveNestedField(object.Object, "status", "withdrawn")
	} else if err := unstructured.SetNestedField(object.Object, *since, "status", "withdrawn"); err != nil {
		return err
	}
	return m.Status().Update(ctx, object)
}
