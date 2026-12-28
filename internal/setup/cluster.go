package setup

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/flanksource/telltale/internal/accessoperator"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// Folder is where the chart mounts the token of setup. It is not where pods have one
// usually, so that nothing else of the server finds and uses it.
const Folder = "/var/run/secrets/telltale-setup"

// Cluster is what setup uses of Kubernetes. It can't change, remove or read a Secret.
type Cluster interface {
	Namespace() string
	// Refuses is what the server needs and may not do, or empty.
	Refuses(ctx context.Context) (string, error)
	// Create makes one object. With try, the cluster only says whether it would.
	Create(ctx context.Context, object *unstructured.Unstructured, try bool) error
	Brokers(ctx context.Context) ([]unstructured.Unstructured, error)
	// Deployment is nil if there is none.
	Deployment(ctx context.Context, name string) (*appsv1.Deployment, error)
}

var (
	deployments = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	reviews     = schema.GroupVersionResource{Group: "authorization.k8s.io", Version: "v1", Resource: "selfsubjectaccessreviews"}
	// creates are the only kinds that setup makes.
	creates = map[string]schema.GroupVersionResource{
		"Secret":            {Version: "v1", Resource: "secrets"},
		"ConfigMap":         {Version: "v1", Resource: "configmaps"},
		accessoperator.Kind: {Group: policy.Group, Version: policy.Version, Resource: accessoperator.Plural},
	}
)

type kubernetes struct {
	client    dynamic.Interface
	namespace string
}

// InCluster is the cluster that the server runs in, or nil if the chart gave it no
// rights. It never uses a kubeconfig, which could be of any cluster.
func InCluster() (Cluster, error) {
	namespace, err := os.ReadFile(filepath.Join(Folder, "namespace"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return nil, fmt.Errorf("%s is there, and KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT are not set", Folder)
	}
	return NewCluster(&rest.Config{
		Host: "https://" + net.JoinHostPort(host, port), BearerTokenFile: filepath.Join(Folder, "token"),
		TLSClientConfig: rest.TLSClientConfig{CAFile: filepath.Join(Folder, "ca.crt")},
	}, strings.TrimSpace(string(namespace)))
}

// NewCluster is one namespace of a cluster.
func NewCluster(config *rest.Config, namespace string) (Cluster, error) {
	if namespace == "" {
		return nil, errors.New("setup needs the namespace that the server runs in")
	}
	config = rest.CopyConfig(config)
	// Its own transport: the default one can record what passes through it.
	config.Dial = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("reach Kubernetes: %w", err)
	}
	return &kubernetes{client: client, namespace: namespace}, nil
}

func (k *kubernetes) Namespace() string { return k.namespace }

func (k *kubernetes) Refuses(ctx context.Context) (string, error) {
	for _, kind := range []string{"Secret", "ConfigMap", accessoperator.Kind} {
		answer, err := k.client.Resource(reviews).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview",
			"spec": map[string]any{"resourceAttributes": map[string]any{"namespace": k.namespace, "verb": "create", "group": creates[kind].Group, "resource": creates[kind].Resource}},
		}}, metav1.CreateOptions{})
		if err != nil {
			return "", err
		}
		allowed, _, err := unstructured.NestedBool(answer.Object, "status", "allowed")
		if err != nil {
			return "", err
		}
		if !allowed {
			return "create " + creates[kind].Resource, nil
		}
	}
	return "", nil
}

func (k *kubernetes) Create(ctx context.Context, object *unstructured.Unstructured, try bool) error {
	resource, ok := creates[object.GetKind()]
	if !ok {
		return fmt.Errorf("setup does not make a %s", object.GetKind())
	}
	options := metav1.CreateOptions{FieldManager: "telltale-setup", FieldValidation: metav1.FieldValidationStrict}
	if try {
		options.DryRun = []string{metav1.DryRunAll}
	}
	_, err := k.client.Resource(resource).Namespace(k.namespace).Create(ctx, object, options)
	return err
}

func (k *kubernetes) Brokers(ctx context.Context) ([]unstructured.Unstructured, error) {
	list, err := k.client.Resource(creates[accessoperator.Kind]).Namespace(k.namespace).List(ctx, metav1.ListOptions{Limit: 100})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

func (k *kubernetes) Deployment(ctx context.Context, name string) (*appsv1.Deployment, error) {
	found, err := k.client.Resource(deployments).Namespace(k.namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var deployment appsv1.Deployment
	return &deployment, runtime.DefaultUnstructuredConverter.FromUnstructured(found.Object, &deployment)
}
