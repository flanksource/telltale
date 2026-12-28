// Package accessoperator runs access brokers on Kubernetes: an AccessBroker resource
// says what one is, and the operator makes the objects that it needs.
package accessoperator

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/flanksource/telltale/pkg/access/kubernetes"
	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// The resource's kind, in the group and version of AccessPolicy.
const (
	Kind    = "AccessBroker"
	Plural  = "accessbrokers"
	CRDFile = "crds/" + policy.Group + "_" + Plural + ".yaml"
)

// GroupVersionKind is that of an AccessBroker.
var GroupVersionKind = schema.GroupVersionKind{Group: policy.Group, Version: policy.Version, Kind: Kind}

// AccessBroker is one access broker, which uses the AccessPolicy and VaultPolicy
// resources of its namespace.
type AccessBroker struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              Spec `json:"spec"`
}

// Spec has the settings of a broker, and what it needs from the cluster.
type Spec struct {
	// Address is part of the trust that clouds and clusters have in the broker.
	Address        string             `json:"address" clicky:"required,title=Address,desc=The https address that people and workloads reach the broker at"`
	SignIn         SignIn             `json:"signIn" clicky:"required,title=Sign-in,desc=Who people sign in with"`
	Administrators []policy.Principal `json:"administrators" clicky:"required,title=Administrators,desc=Who can change the policies or deploy the broker; they can see and revoke every grant"`
	Issuers        []identity.Config  `json:"issuers,omitempty" clicky:"title=Issuers,desc=Who signs the tokens of workloads; the audience is the address of the broker"`
	// Clusters are what kubernetes roles name.
	Clusters     map[string]kubernetes.Cluster `json:"clusters,omitempty" clicky:"title=Clusters,desc=Where each cluster is by its name in the policies"`
	GCPProvider  string                        `json:"gcpProvider,omitempty" clicky:"title=Google Cloud provider,desc=The workload identity provider that trusts the broker"`
	GoogleGroups *GoogleGroups                 `json:"googleGroups,omitempty" clicky:"title=Google groups,desc=How to look up the groups that policies name"`
	// AccessGateway is Telltale's own, and not one of the Gateway API.
	AccessGateway string `json:"accessGateway,omitempty" clicky:"title=Access gateway,desc=The address of the access gateway for roles with the access remote-proxy"`
	// SecretName is a Secret with SIGNING_KEY and what signIn.clientSecret names.
	SecretName     string         `json:"secretName" clicky:"required,title=Secret,desc=The Secret with SIGNING_KEY and the client secret; each key becomes a file"`
	Storage        Storage        `json:"storage,omitempty" clicky:"title=Storage,desc=The volume with the grants and their record"`
	ServiceAccount ServiceAccount `json:"serviceAccount,omitempty" clicky:"title=Service account,desc=Who the broker is for the cluster and for clouds"`
	Route          *Route         `json:"route,omitempty" clicky:"title=Route,desc=Makes a Gateway and an HTTPRoute for the address; without it something else has to end TLS"`
}

// SignIn is the provider that people sign in with.
type SignIn struct {
	Name         string `json:"name" clicky:"required,title=Name,desc=How policies name this provider"`
	Issuer       string `json:"issuer" clicky:"required,title=Issuer,desc=The issuer of its ID tokens such as https://accounts.google.com"`
	ClientID     string `json:"clientID" clicky:"required,title=Client ID,desc=The client that you registered with the provider"`
	ClientSecret string `json:"clientSecret" clicky:"required,title=Client secret,desc=The key of the client secret in the Secret; not the secret itself"`
	// Require says whose people may sign in: anybody has an account with a public
	// provider.
	Require map[string]string `json:"require" clicky:"required,title=Required claims,desc=Claims that say whose people may sign in such as hd for a Google Workspace domain"`
}

// GoogleGroups looks up the groups of people.
type GoogleGroups struct {
	Account  string `json:"account" clicky:"required,title=Account,desc=The service account that can read the groups"`
	Provider string `json:"provider" clicky:"required,title=Provider,desc=The workload identity provider that trusts the broker"`
}

// Storage is the volume of the SQLite file.
type Storage struct {
	Size      string `json:"size,omitempty" clicky:"title=Size,desc=Defaults to 1Gi"`
	ClassName string `json:"className,omitempty" clicky:"title=Storage class,desc=Defaults to that of the cluster"`
}

// ServiceAccount is that of the broker, which has its name.
type ServiceAccount struct {
	Annotations map[string]string `json:"annotations,omitempty" clicky:"title=Annotations,desc=Such as those that make it an account of a cloud"`
}

// Route is how the Gateway API reaches the broker.
type Route struct {
	GatewayClassName string            `json:"gatewayClassName" clicky:"required,title=Gateway class,desc=The GatewayClass that the Gateway is made with"`
	Annotations      map[string]string `json:"annotations,omitempty" clicky:"title=Annotations,desc=For the Gateway such as cert-manager.io/cluster-issuer"`
}

// CRD is the AccessBroker CustomResourceDefinition.
func CRD() ([]byte, error) {
	reflected, err := definition.SchemaOf(AccessBroker{})
	if err != nil {
		return nil, err
	}
	return definition.CRDOf(definition.Resource{Kind: Kind, Plural: Plural, Source: "internal/accessoperator", Schema: reflected, Status: true})
}

func decode(object *unstructured.Unstructured) (*AccessBroker, error) {
	document := object.DeepCopy()
	delete(document.Object, "status")
	var broker AccessBroker
	if err := runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(document.Object, &broker, true); err != nil {
		return nil, err
	}
	return &broker, broker.Validate()
}

// labels end where a pod's labels and a Service's name do.
const maxName = 63

var secretKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Validate refuses what the broker would not start with, as far as that shows before
// it has its secrets.
func (b *AccessBroker) Validate() error {
	var errs []error
	if len(b.Name) > maxName {
		errs = append(errs, fmt.Errorf("metadata.name is longer than %d characters", maxName))
	}
	at, err := url.Parse(b.Spec.Address)
	if err != nil || at.Scheme != "https" || at.Hostname() == "" || at.User != nil || at.Path != "" || at.RawQuery != "" || at.Fragment != "" {
		errs = append(errs, fmt.Errorf("spec.address %q is not an https address without a path", b.Spec.Address))
	} else if b.Spec.Route != nil && at.Port() != "" {
		errs = append(errs, fmt.Errorf("spec.address %q: a route is on port 443 alone", b.Spec.Address))
	}
	if len(b.Spec.SignIn.Require) == 0 {
		errs = append(errs, errors.New(`spec.signIn.require: say whose people may sign in, such as {"hd": "example.com"}`))
	}
	if !secretKey.MatchString(b.Spec.SignIn.ClientSecret) {
		errs = append(errs, errors.New("spec.signIn.clientSecret is not the name of a key in the Secret"))
	}
	if b.Spec.SecretName == "" {
		errs = append(errs, errors.New("spec.secretName is empty"))
	}
	if len(b.Spec.Administrators) == 0 {
		errs = append(errs, errors.New("spec.administrators: there are none"))
	}
	for i, one := range b.Spec.Administrators {
		if err := one.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("spec.administrators[%d]: %w", i, err))
		}
	}
	if len(b.Spec.Issuers) > 0 {
		if err := identity.ValidateConfigs(b.Spec.Issuers); err != nil {
			errs = append(errs, fmt.Errorf("spec.issuers: %w", err))
		}
	}
	for i, one := range b.Spec.Issuers {
		if one.Name == "" {
			errs = append(errs, fmt.Errorf("spec.issuers[%d] has no name", i))
		}
	}
	if _, err := kubernetes.NewIssuer(nil, b.Spec.Clusters); err != nil {
		errs = append(errs, fmt.Errorf("spec.clusters: %w", err))
	}
	if _, err := b.Spec.Storage.size(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (s Storage) size() (resource.Quantity, error) {
	if s.Size == "" {
		return resource.MustParse("1Gi"), nil
	}
	size, err := resource.ParseQuantity(s.Size)
	if err != nil || size.Sign() <= 0 {
		return size, fmt.Errorf("spec.storage.size %q is not a size", s.Size)
	}
	return size, nil
}

// setting is one that `telltale access serve` reads from its environment.
type setting struct{ name, value string }

// settings are in a fixed order, so that the same spec makes the same pod.
func (s Spec) settings() ([]setting, error) {
	signIn := map[string]any{"address": s.Address, "provider": map[string]any{
		"name": s.SignIn.Name, "issuer": s.SignIn.Issuer, "client_id": s.SignIn.ClientID, "secret": s.SignIn.ClientSecret, "require": s.SignIn.Require,
	}}
	var made []setting
	for _, one := range []struct {
		name  string
		set   bool
		value any
	}{
		{"SIGN_IN", true, signIn},
		{"ADMINISTRATORS", true, s.Administrators},
		{"ISSUERS", len(s.Issuers) > 0, s.Issuers},
		{"CLUSTERS", len(s.Clusters) > 0, s.Clusters},
		{"GOOGLE_GROUPS", s.GoogleGroups != nil, s.GoogleGroups},
	} {
		if !one.set {
			continue
		}
		text, err := json.Marshal(one.value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", one.name, err)
		}
		made = append(made, setting{one.name, string(text)})
	}
	if s.GCPProvider != "" {
		made = append(made, setting{"GCP_PROVIDER", s.GCPProvider})
	}
	if s.AccessGateway != "" {
		made = append(made, setting{"GATEWAY", s.AccessGateway})
	}
	return made, nil
}
