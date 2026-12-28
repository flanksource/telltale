package accessoperator

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/telltale/pkg/definition"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// The AccessGateway's kind, in the group and version of AccessPolicy.
const (
	GatewayKind    = "AccessGateway"
	GatewayPlural  = "accessgateways"
	GatewayCRDFile = "crds/" + policy.Group + "_" + GatewayPlural + ".yaml"
)

var accessGatewayKind = schema.GroupVersionKind{Group: policy.Group, Version: policy.Version, Kind: GatewayKind}

// AccessGateway is one access gateway, which serves the remote-proxy roles of an
// AccessBroker with the Connection resources of its own namespace.
type AccessGateway struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              GatewaySpec `json:"spec"`
}

// GatewaySpec says what a gateway serves, and on which one platform.
type GatewaySpec struct {
	// Address is what the broker makes passes for.
	Address   string    `json:"address" clicky:"required,title=Address,desc=The https address that people and workloads reach the gateway at; the broker has it as accessGateway and the namespace of the gateway as accessGatewayNamespace"`
	BrokerRef BrokerRef `json:"brokerRef" clicky:"required,title=Broker,desc=The AccessBroker whose policies and passes count"`
	// Policies picks some of the broker's AccessPolicies. Nil is all of them.
	Policies    []policy.Selector           `json:"policies,omitempty" clicky:"title=Policies,desc=Which AccessPolicies of the broker to serve; left out means all"`
	Connections []policy.ConnectionSelector `json:"connections" clicky:"required,title=Connections,desc=Which Connections of this namespace or of a plugin give the upstreams their credentials"`
	Vault       *Vault                      `json:"vault,omitempty" clicky:"title=Vault,desc=The offline hub of a Telltale vault that Connections can take a secret from"`
	Kubernetes  *Kubernetes                 `json:"kubernetes,omitempty" clicky:"title=Kubernetes,desc=Runs the gateway as pods in this namespace"`
	Cloudflare  *Cloudflare                 `json:"cloudflare,omitempty" clicky:"title=Cloudflare,desc=Publishes the gateway as a Worker at Cloudflare where the credentials are then stored too"`
}

// BrokerRef names an AccessBroker.
type BrokerRef struct {
	Name      string `json:"name" clicky:"required,title=Name,desc=The name of the AccessBroker"`
	Namespace string `json:"namespace" clicky:"required,title=Namespace,desc=The namespace of the AccessBroker; never that of the gateway which could read the Secrets of the broker there"`
}

// Vault is the hub that the connection plugin of the Telltale vault asks.
type Vault struct {
	Hub  string `json:"hub" clicky:"required,title=Hub,desc=The address of the offline hub: https with a role or http on a tailnet"`
	Role string `json:"role,omitempty" clicky:"title=Role,desc=The role of the broker whose token the hub accepts"`
	// Tokens are by the name that a Connection uses.
	Tokens      map[string]Token `json:"tokens,omitempty" clicky:"title=Tokens,desc=Connections that are a token which the hub makes with a secret"`
	CAConfigMap *CAConfigMap     `json:"caConfigMap,omitempty" clicky:"title=Authorities,desc=A ConfigMap of this namespace with further certificate authorities for the hub and the broker"`
}

// Token is one for the hub to make with a secret that it keeps.
type Token struct {
	Secret string         `json:"secret" clicky:"required,title=Secret,desc=The name of the secret in the hub"`
	Input  map[string]any `json:"input,omitempty" clicky:"title=Input,desc=What the token is for such as a repository"`
}

// CAConfigMap is a PEM file in a ConfigMap.
type CAConfigMap struct {
	Name string `json:"name" clicky:"required,title=Name,desc=The name of the ConfigMap"`
	Key  string `json:"key" clicky:"required,title=Key,desc=The key with the certificates in PEM"`
}

// Kubernetes is a gateway of pods.
type Kubernetes struct {
	Replicas       *int32         `json:"replicas,omitempty" clicky:"title=Replicas,desc=Defaults to 2"`
	ServiceAccount ServiceAccount `json:"serviceAccount,omitempty" clicky:"title=Service account,desc=Who the gateway is for the cluster and for clouds"`
	Route          *Route         `json:"route,omitempty" clicky:"title=Route,desc=Makes a Gateway and an HTTPRoute for the address; without it something else has to end TLS"`
}

// GatewayCRD is the AccessGateway CustomResourceDefinition. Beside the conditions, its
// status has what the pods say that they serve.
func GatewayCRD() ([]byte, error) {
	reflected, err := definition.SchemaOf(AccessGateway{})
	if err != nil {
		return nil, err
	}
	generated, err := definition.CRDOf(definition.Resource{Kind: GatewayKind, Plural: GatewayPlural, Source: "internal/accessoperator", Schema: reflected, Status: true})
	if err != nil {
		return nil, err
	}
	note, _, _ := bytes.Cut(generated, []byte("\n"))
	var crd map[string]any
	if err := yaml.Unmarshal(generated, &crd); err != nil {
		return nil, err
	}
	versions, _, err := unstructured.NestedSlice(crd, "spec", "versions")
	if err != nil || len(versions) != 1 {
		return nil, fmt.Errorf("the CRD of %s has %d versions and not one: %w", GatewayKind, len(versions), err)
	}
	for name, schema := range map[string]map[string]any{"serving": serving(), "cloudflare": publishedAt(), "withdrawn": {"type": "string", "description": "Since when a gateway at Cloudflare has to be down, as the operator says"}} {
		if err := unstructured.SetNestedField(versions[0].(map[string]any), schema, "schema", "openAPIV3Schema", "properties", "status", "properties", name); err != nil {
			return nil, err
		}
	}
	if err := unstructured.SetNestedSlice(crd, versions, "spec", "versions"); err != nil {
		return nil, err
	}
	text, err := yaml.Marshal(crd)
	if err != nil {
		return nil, err
	}
	return append(append(note, '\n'), text...), nil
}

// serving is the schema of what the pods of a gateway write.
func serving() map[string]any {
	text := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	list := func(description string, fields map[string]any, required ...any) map[string]any {
		return map[string]any{"type": "array", "description": description, "x-kubernetes-list-type": "atomic", "items": map[string]any{
			"type": "object", "properties": fields, "required": required,
		}}
	}
	return map[string]any{"type": "object", "description": "What the gateway serves, as its pods say", "properties": map[string]any{
		"observedGeneration": map[string]any{"type": "integer", "format": "int64", "description": "The metadata.generation that this is about"},
		"roles": list("The roles that the policies give to this gateway", map[string]any{
			"name": text("The name of the role"), "policy": text("The AccessPolicy that has it"),
			"ready": map[string]any{"type": "boolean", "description": "Whether the gateway serves it"}, "reason": text("Otherwise why not"),
		}, "name", "policy", "ready"),
		"connections": list("The Connections that spec.connections picks", map[string]any{
			"name": text("The name of the Connection"), "type": text("Its type such as anthropic"),
			"source": text("Where its credential comes from: none or secret or configMap or oidc or connection or plugin"),
		}, "name", "type", "source"),
	}}
}

// publishedAt is the schema of what the publisher of a gateway writes.
func publishedAt() map[string]any {
	fields := map[string]any{}
	for name, description := range map[string]string{
		"account": "The ID of the account", "store": "The ID of the Secrets Store", "address": "The address of the gateway", "worker": "The name of the Worker",
		"version": "The version of the Worker that gets the requests", "release": "The digest of what that version is made of",
		"before": "The version to go back to if this one does not answer", "beforeRelease": "The digest of that version", "problem": "Why the gateway is not as the resources say",
	} {
		fields[name] = map[string]any{"type": "string", "description": description}
	}
	fields["answered"] = map[string]any{"type": "boolean", "description": "Whether the version has answered"}
	one := map[string]any{}
	for name, description := range map[string]string{"name": "The name of the Connection", "secret": "The name of its secret in the Secrets Store", "origin": "The only place that it goes to", "header": "The header that it is sent in"} {
		one[name] = map[string]any{"type": "string", "description": description}
	}
	fields["credentials"] = map[string]any{"type": "array", "nullable": true, "description": "The credentials that are stored there, without their values", "x-kubernetes-list-type": "atomic", "items": map[string]any{
		"type": "object", "properties": one, "required": []any{"name", "secret", "origin", "header"},
	}}
	return map[string]any{"type": "object", "description": "What the gateway has at Cloudflare, as its publisher says. Whatever is not here is not of this gateway", "properties": fields}
}

func decodeGateway(object *unstructured.Unstructured) (*AccessGateway, error) {
	var gateway AccessGateway
	if err := read(object, &gateway); err != nil {
		return nil, err
	}
	return &gateway, gateway.Validate()
}

// called is the name of what a gateway makes, which is never that of what a broker makes.
func called(gateway string) string { return gateway + "-access-gateway" }

func checkBrokerNamespace(gateway, broker string) error {
	if broker == "" {
		return errors.New("spec.brokerRef.namespace is empty")
	}
	if broker == gateway {
		return errors.New("spec.brokerRef.namespace is that of the gateway: " + apart)
	}
	return nil
}

// Validate refuses what the gateway would not start with.
func (g *AccessGateway) Validate() error {
	var errs []error
	if wrong := validation.IsDNS1035Label(called(g.Name)); len(wrong) > 0 {
		errs = append(errs, fmt.Errorf("metadata.name: with -access-gateway after it, it can't name a Service: %s", strings.Join(wrong, "; ")))
	}
	if g.Spec.BrokerRef.Name == "" {
		errs = append(errs, errors.New("spec.brokerRef.name is empty"))
	}
	errs = append(errs, checkBrokerNamespace(g.Namespace, g.Spec.BrokerRef.Namespace))
	if g.Spec.Policies != nil && len(g.Spec.Policies) == 0 {
		errs = append(errs, errors.New("spec.policies is an empty list, which picks nothing: leave it out for all, or say which"))
	}
	for i, one := range g.Spec.Policies {
		if err := one.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("spec.policies[%d]: %w", i, err))
		}
	}
	if len(g.Spec.Connections) == 0 {
		errs = append(errs, errors.New("spec.connections: say which Connections the gateway may use"))
	}
	for i, one := range g.Spec.Connections {
		if err := one.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("spec.connections[%d]: %w", i, err))
		}
	}
	if g.Spec.Vault != nil {
		errs = append(errs, g.Spec.Vault.validate())
	}
	on, err := g.Spec.platform()
	if err != nil {
		// Without a platform there is no route.
		return errors.Join(append(errs, checkAddress("spec.address", g.Spec.Address, false), err)...)
	}
	return errors.Join(append(errs, on.validate(g))...)
}

func (v *Vault) validate() error {
	var errs []error
	at, err := url.Parse(v.Hub)
	switch {
	case err != nil || at.Hostname() == "" || (at.Scheme != "https" && at.Scheme != "http") || at.Scheme+"://"+at.Host != v.Hub:
		errs = append(errs, fmt.Errorf("spec.vault.hub %q is not an address without a path, such as https://hub.example.com", v.Hub))
	case at.Scheme == "https" && v.Role == "":
		errs = append(errs, errors.New("spec.vault.role: a hub at https needs the token of a role of the broker"))
	case at.Scheme == "http" && v.Role != "":
		errs = append(errs, fmt.Errorf("spec.vault.hub %q: the token of a role must not go over plain HTTP", v.Hub))
	case at.Scheme == "http" && v.CAConfigMap != nil:
		errs = append(errs, errors.New("spec.vault.caConfigMap is for a hub at https"))
	}
	for name, token := range v.Tokens {
		if name == "" || strings.ContainsAny(name, "/%@?# \t\n") {
			errs = append(errs, fmt.Errorf("spec.vault.tokens: %q is not a name without / %% @ ? # or a space", name))
		}
		if token.Secret == "" {
			errs = append(errs, fmt.Errorf("spec.vault.tokens.%s.secret is empty", name))
		}
	}
	if ca := v.CAConfigMap; ca != nil && (ca.Name == "" || ca.Key == "") {
		errs = append(errs, errors.New("spec.vault.caConfigMap needs a name and a key"))
	}
	return errors.Join(errs...)
}

const (
	// identityDir has a token of the pod's service account for the broker and nobody else,
	// in the file broker.
	identityDir = "/var/run/secrets/telltale"
	caDir       = "/etc/telltale/vault-ca"
	pluginsDir  = "/usr/local/lib/telltale/plugins"
)

// settings are in a fixed order, so that the same spec makes the same pod.
func (g *AccessGateway) settings(of brokerAt) ([]setting, error) {
	vault := Vault{}
	if g.Spec.Vault != nil {
		vault = *g.Spec.Vault
	}
	return encode([]given{
		{"GATEWAY", true, g.Spec.Address},
		{"BROKER", true, of.address},
		{"POLICIES_NAMESPACE", true, of.namespace},
		{"POLICIES", len(g.Spec.Policies) > 0, g.Spec.Policies},
		{"CONNECTIONS", true, g.Spec.Connections},
		{"NAMESPACE", true, g.Namespace},
		{"NAME", true, g.Name},
		{"CONNECTION_PLUGINS_DIR", true, pluginsDir},
		{"TELLTALE_VAULT_HUB", vault.Hub != "", vault.Hub},
		{"TELLTALE_VAULT_ROLE", vault.Role != "", vault.Role},
		{"TELLTALE_VAULT_BROKER", vault.Role != "", of.address},
		{"TELLTALE_VAULT_TOKEN_FILE", vault.Role != "", identityDir + "/broker"},
		{"TELLTALE_VAULT_CA", vault.CAConfigMap != nil, caDir + "/ca.crt"},
		{"TELLTALE_VAULT_TOKENS", len(vault.Tokens) > 0, vault.Tokens},
	})
}
