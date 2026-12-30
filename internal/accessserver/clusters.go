package accessserver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/flanksource/commons-db/models"
	"github.com/flanksource/commons-db/types"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/clientcmd/api"

	"github.com/flanksource/telltale/internal/accessresources"
	"github.com/flanksource/telltale/pkg/access/kubernetes"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

var configMaps = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}

// clusters are the Connection resources of type kubernetes that CLUSTER_CONNECTIONS
// picks. The broker signs its own tokens for them, so none may bring a credential.
type clusters struct {
	configMaps dynamic.ResourceInterface
	selectors  []policy.ConnectionSelector
	log        func(any)

	mu      sync.RWMutex
	known   map[string]kubernetes.Cluster
	refused map[string]string
}

// newClusters is nil without CLUSTER_CONNECTIONS.
func newClusters(o Options) (*clusters, error) {
	selectors, err := accessresources.ReadSelectors[policy.ConnectionSelector]("CLUSTER_CONNECTIONS", o.Setting("CLUSTER_CONNECTIONS"))
	if err != nil || selectors == nil {
		return nil, err
	}
	if slices.ContainsFunc(selectors, func(s policy.ConnectionSelector) bool { return len(s.Refs) > 0 }) {
		return nil, errors.New("CLUSTER_CONNECTIONS: refs name connections of plugins, which the broker does not run")
	}
	return &clusters{configMaps: o.Resources.Resource(configMaps).Namespace(o.Namespace), selectors: selectors, log: o.Log}, nil
}

func (c *clusters) find(name string) (kubernetes.Cluster, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if why, is := c.refused[name]; is {
		return kubernetes.Cluster{}, fmt.Errorf("cluster %q cannot be used: %s", name, why)
	}
	cluster, is := c.known[name]
	if !is {
		return kubernetes.Cluster{}, kubernetes.Unknown(name)
	}
	return cluster, nil
}

// take takes up the connections as they are now.
func (c *clusters) take(ctx context.Context, objects []*unstructured.Unstructured) {
	known, refused := map[string]kubernetes.Cluster{}, map[string]string{}
	for _, one := range accessresources.Selected(c.selectors, objects) {
		// A selector may pick those of other types too, which no role can name.
		if one.Err == nil && one.Model.Type != models.ConnectionTypeKubernetes {
			continue
		}
		cluster, err := c.cluster(ctx, one)
		if err != nil {
			refused[one.Name] = err.Error()
			continue
		}
		known[one.Name] = cluster
	}
	c.mu.Lock()
	before := c.refused
	c.known, c.refused = known, refused
	c.mu.Unlock()
	for name, why := range refused {
		if before[name] != why {
			c.log(event{Event: "cluster", Kind: accessresources.Connections.Resource, Name: name, Reason: why})
		}
	}
}

func (c *clusters) cluster(ctx context.Context, one accessresources.Connection) (kubernetes.Cluster, error) {
	if one.Err != nil {
		return kubernetes.Cluster{}, one.Err
	}
	if len(one.Spec.Properties) > 0 || len(one.Spec.Secrets) > 0 || one.Model.InsecureTLS || one.Model.Username != "" || one.Model.Password != "" || one.Model.URL != "" {
		return kubernetes.Cluster{}, errors.New("a cluster of the broker is a kubeconfig alone, in spec.kubernetes.certificate")
	}
	text, err := c.kubeconfig(ctx, one.Model.Certificate)
	if err != nil {
		return kubernetes.Cluster{}, err
	}
	return readKubeconfig(text)
}

func (c *clusters) kubeconfig(ctx context.Context, from string) (string, error) {
	var at types.EnvVar
	if err := at.Scan(from); err != nil {
		return "", errors.New("spec.kubernetes.certificate is not a kubeconfig, or a key of a ConfigMap")
	}
	if at.ValueFrom == nil {
		return at.ValueStatic, nil
	}
	ref := at.ValueFrom.ConfigMapKeyRef
	if ref == nil {
		return "", errors.New("its kubeconfig may come from a ConfigMap or be in the resource: the broker reads no Secrets for clusters and runs no plugins")
	}
	object, err := c.configMaps.Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("the ConfigMap %s: %w", ref.Name, err)
	}
	text, found, err := unstructured.NestedString(object.Object, "data", ref.Key)
	if err != nil || !found {
		return "", fmt.Errorf("the ConfigMap %s has no %s", ref.Name, ref.Key)
	}
	return text, nil
}

// readKubeconfig is the cluster of the current context, or the only one. Its errors have
// nothing of the text, which could be a credential.
func readKubeconfig(text string) (kubernetes.Cluster, error) {
	var none kubernetes.Cluster
	config, err := clientcmd.Load([]byte(text))
	if err != nil {
		return none, errors.New("its kubeconfig cannot be read")
	}
	for name, user := range config.AuthInfos {
		if withCredential(user) {
			return none, fmt.Errorf("the user %s of its kubeconfig has a credential, and the broker signs its own: leave users out", name)
		}
	}
	var cluster *api.Cluster
	if at := config.Contexts[config.CurrentContext]; at != nil {
		cluster = config.Clusters[at.Cluster]
	} else if config.CurrentContext == "" && len(config.Clusters) == 1 {
		for _, only := range config.Clusters {
			cluster = only
		}
	}
	switch {
	case cluster == nil:
		return none, errors.New("its kubeconfig does not say which cluster it is for: set current-context, or leave one cluster")
	case cluster.InsecureSkipTLSVerify:
		return none, errors.New("its kubeconfig has insecure-skip-tls-verify, so anybody on the way would get the tokens")
	case cluster.CertificateAuthority != "":
		return none, errors.New("its kubeconfig names a file for the certificate authority: use certificate-authority-data")
	case cluster.ProxyURL != "" || cluster.TLSServerName != "":
		return none, errors.New("its kubeconfig has a proxy-url or tls-server-name, which people would not get from the broker")
	}
	made := kubernetes.Cluster{Server: strings.TrimSpace(cluster.Server), CA: string(cluster.CertificateAuthorityData)}
	return made, made.Validate()
}

// withCredential is whether a user is more than a name. An impersonated one counts too:
// the broker says who somebody is.
func withCredential(user *api.AuthInfo) bool {
	plain := user.DeepCopy()
	plain.LocationOfOrigin, plain.Extensions = "", nil
	return !equality.Semantic.DeepEqual(plain, &api.AuthInfo{})
}
