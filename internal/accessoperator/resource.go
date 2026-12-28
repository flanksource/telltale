// Package accessoperator runs access brokers and access gateways on Kubernetes: an
// AccessBroker or AccessGateway resource says what one is, and the operator makes the
// objects that it needs.
package accessoperator

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"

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

var brokerKind = schema.GroupVersionKind{Group: policy.Group, Version: policy.Version, Kind: Kind}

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
	SignIn         *SignIn            `json:"signIn,omitempty" clicky:"title=Sign-in,desc=Who people sign in with; required unless issuers lists at least one workload issuer"`
	Administrators []policy.Principal `json:"administrators" clicky:"required,title=Administrators,desc=Who can change the policies or deploy the broker; they can see and revoke every grant"`
	Issuers        []identity.Config  `json:"issuers,omitempty" clicky:"title=Issuers,desc=Who signs the tokens of workloads; the audience is the address of the broker"`
	// Clusters are what kubernetes roles name: the broker takes the server and the CA of
	// each, and signs tokens of its own.
	Clusters     []policy.ConnectionSelector `json:"clusters,omitempty" clicky:"title=Clusters,desc=The Connections of type kubernetes in this namespace that policies can name as a cluster; none may have a credential"`
	GCPProvider  string                      `json:"gcpProvider,omitempty" clicky:"title=Google Cloud provider,desc=The workload identity provider that trusts the broker"`
	GoogleGroups *GoogleGroups               `json:"googleGroups,omitempty" clicky:"title=Google groups,desc=How to look up the groups that policies name"`
	// AccessGateway is Telltale's own, and not one of the Gateway API.
	AccessGateway string `json:"accessGateway,omitempty" clicky:"title=Access gateway,desc=The address of the access gateway for roles with the access remote-proxy"`
	// AccessGatewayNamespace is the other half of the broker's consent: an address is
	// public, so anybody could make a gateway with it.
	AccessGatewayNamespace string `json:"accessGatewayNamespace,omitempty" clicky:"title=Access gateway namespace,desc=The namespace of the AccessGateway that the operator runs; leave it out for one that runs elsewhere"`
	// SecretName is a Secret with SIGNING_KEY and, for people, what signIn.clientSecret names.
	SecretName     string         `json:"secretName" clicky:"required,title=Secret,desc=The Secret with SIGNING_KEY and the client secret if signIn is set; each key becomes a file"`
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

// ServiceAccount is who a broker or a gateway is.
type ServiceAccount struct {
	Annotations map[string]string `json:"annotations,omitempty" clicky:"title=Annotations,desc=Such as those that make it an account of a cloud"`
}

// Route is how the Gateway API reaches a broker or a gateway.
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
	spec := reflected["properties"].(map[string]any)["spec"].(map[string]any)
	spec["x-kubernetes-validations"] = []map[string]string{{"rule": "has(self.signIn) || (has(self.issuers) && size(self.issuers) > 0)"}}
	return definition.CRDOf(definition.Resource{Kind: Kind, Plural: Plural, Source: "internal/accessoperator", Schema: reflected, Status: true})
}

func decode(object *unstructured.Unstructured) (*AccessBroker, error) {
	var broker AccessBroker
	if err := read(object, &broker); err != nil {
		return nil, err
	}
	return &broker, broker.Validate()
}

// read is strict, and leaves out the status, which is not of whoever wrote the spec.
func read(object *unstructured.Unstructured, into any) error {
	document := object.DeepCopy()
	delete(document.Object, "status")
	return runtime.DefaultUnstructuredConverter.FromUnstructuredWithValidation(document.Object, into, true)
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
	errs = append(errs, checkAddress("spec.address", b.Spec.Address, b.Spec.Route != nil))
	if b.Spec.SignIn == nil && len(b.Spec.Issuers) == 0 {
		errs = append(errs, errors.New("set spec.signIn, spec.issuers or both"))
	}
	if b.Spec.SignIn != nil && len(b.Spec.SignIn.Require) == 0 {
		errs = append(errs, errors.New(`spec.signIn.require: say whose people may sign in, such as {"hd": "example.com"}`))
	}
	if b.Spec.SignIn != nil && !secretKey.MatchString(b.Spec.SignIn.ClientSecret) {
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
	for i, one := range b.Spec.Clusters {
		if err := checkCluster(one); err != nil {
			errs = append(errs, fmt.Errorf("spec.clusters[%d]: %w", i, err))
		}
	}
	errs = append(errs, b.checkGatewayNamespace())
	if _, err := b.Spec.Storage.size(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// apart is what to do about a gateway whose pods could read the Secrets of a broker, with
// its SIGNING_KEY.
const apart = "a gateway can read the Secrets of its namespace, so give it a namespace of its own"

func (b *AccessBroker) checkGatewayNamespace() error {
	namespace := b.Spec.AccessGatewayNamespace
	if namespace == "" {
		return nil
	}
	var errs []error
	if wrong := validation.IsDNS1123Label(namespace); len(wrong) > 0 {
		errs = append(errs, fmt.Errorf("spec.accessGatewayNamespace %q is not the name of a namespace: %s", namespace, strings.Join(wrong, "; ")))
	}
	if b.Spec.AccessGateway == "" {
		errs = append(errs, errors.New("spec.accessGatewayNamespace needs spec.accessGateway, the address of that gateway"))
	}
	if namespace == b.Namespace {
		errs = append(errs, errors.New("spec.accessGatewayNamespace is that of the broker: "+apart))
	}
	return errors.Join(errs...)
}

// checkAddress takes an https address without a path, and with a route also without a port.
func checkAddress(field, address string, route bool) error {
	at, err := url.Parse(address)
	if err != nil || at.Hostname() == "" || "https://"+at.Host != address {
		return fmt.Errorf("%s %q is not an https address without a path", field, address)
	}
	if route && at.Port() != "" {
		return fmt.Errorf("%s %q: a route is on port 443 alone", field, address)
	}
	return nil
}

func checkCluster(one policy.ConnectionSelector) error {
	if len(one.Refs) > 0 {
		return errors.New("refs: a cluster is a Connection resource of this namespace, which refs do not name")
	}
	if slices.ContainsFunc(one.Types, func(kind string) bool { return kind != "kubernetes" }) {
		return errors.New("types: a cluster is a Connection of type kubernetes")
	}
	return one.Validate()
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

// settings are in a fixed order, so that the same spec makes the same pod.
func (s Spec) settings() ([]setting, error) {
	var signIn map[string]any
	if p := s.SignIn; p != nil {
		signIn = map[string]any{"address": s.Address, "provider": map[string]any{
			"name": p.Name, "issuer": p.Issuer, "client_id": p.ClientID, "secret": p.ClientSecret, "require": p.Require,
		}}
	}
	return encode([]given{
		{"BROKER_ADDRESS", s.SignIn == nil, s.Address},
		{"SIGN_IN", s.SignIn != nil, signIn},
		{"ADMINISTRATORS", true, s.Administrators},
		{"ISSUERS", len(s.Issuers) > 0, s.Issuers},
		{"CLUSTER_CONNECTIONS", len(s.Clusters) > 0, s.Clusters},
		{"GOOGLE_GROUPS", s.SignIn != nil && s.GoogleGroups != nil, s.GoogleGroups},
		{"GCP_PROVIDER", s.GCPProvider != "", s.GCPProvider},
		{"GATEWAY", s.AccessGateway != "", s.AccessGateway},
	})
}
