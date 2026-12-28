package setup

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/flanksource/telltale/internal/accessoperator"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/signin"
)

const (
	signingKeyBits    = 2048
	signingKeyName    = "SIGNING_KEY"
	maxAdministrators = 50
	maxText           = 1024
)

// AccessInput is what a person says of a broker.
type AccessInput struct {
	Name           string   `json:"name"`
	Address        string   `json:"address"`
	SignIn         SignIn   `json:"signIn"`
	Administrators []string `json:"administrators"`
	Route          *Route   `json:"route,omitempty"`
}

// SignIn is the provider that people sign in with.
type SignIn struct {
	Provider     string `json:"provider"`
	Issuer       string `json:"issuer"`
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	Domain       string `json:"domain"`
	Organization string `json:"organization"`
	// Require are claims that a token must have, for a provider other than Google.
	Require map[string]string `json:"require,omitempty"`
}

// Route is how the Gateway API reaches the broker.
type Route struct {
	GatewayClassName string            `json:"gatewayClassName"`
	Annotations      map[string]string `json:"annotations"`
}

// administrator is one address, and not a pattern of some.
var administrator = regexp.MustCompile(`^[^\s@:*?\[\]\\]+@[^\s@:*?\[\]\\]+$`)

// PlanAccess is what a broker needs, with a new signing key.
func (s *Service) PlanAccess(token string, in AccessInput) (*Plan, error) {
	if err := s.within(token); err != nil {
		return nil, err
	}
	broker, err := in.broker(s.namespace())
	if err != nil {
		return nil, err
	}
	key, err := signingKey()
	if err != nil {
		return nil, err
	}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(broker)
	if err != nil {
		return nil, err
	}
	resource := &unstructured.Unstructured{Object: content}
	unstructured.RemoveNestedField(content, "metadata", "creationTimestamp")
	for _, name := range []string{"storage", "serviceAccount"} {
		unstructured.RemoveNestedField(content, "spec", name)
	}
	secret := broker.Spec.SignIn.ClientSecret
	p := &plan{
		broker: broker.Name, objects: []*unstructured.Unstructured{
			secretOf(broker.Namespace, broker.Name, map[string]any{signingKeyName: key, secret: strings.TrimSpace(in.SignIn.ClientSecret)}),
			resource,
		},
		result: Result{Address: broker.Spec.Address, Next: []Next{{Title: "Sign in", Command: "telltale access login --broker " + broker.Spec.Address}}},
	}
	made := "its pod, volume and Service"
	if broker.Spec.Route != nil {
		made = "its pod, volume, Service, Gateway and HTTPRoute"
	}
	p.shown.Steps = []string{
		fmt.Sprintf("Make the Secret %s, with a new signing key as %s and the client secret as %s", broker.Name, signingKeyName, secret),
		fmt.Sprintf("Make the AccessBroker %s, for which the operator makes %s", broker.Name, made),
		"Wait until the broker runs",
	}
	p.shown.Warnings = in.warnings(broker)
	return s.keep(token, p)
}

func (in AccessInput) warnings(broker *accessoperator.AccessBroker) []string {
	var claims []string
	for _, name := range slices.Sorted(maps.Keys(broker.Spec.SignIn.Require)) {
		claims = append(claims, name+" = "+broker.Spec.SignIn.Require[name])
	}
	warnings := []string{
		fmt.Sprintf("The client at %s needs the redirect URI %s/callback.", broker.Spec.SignIn.Issuer, broker.Spec.Address),
		fmt.Sprintf("Only people whose ID token has %s can sign in.", strings.Join(claims, " and ")),
		"Whoever can change things in this namespace can give themselves any role of the broker.",
	}
	if broker.Spec.Route == nil {
		return append(warnings, fmt.Sprintf("Without a route, something else has to end TLS for %s, and send it to port 8080 of the Service %s.", broker.Spec.Address, broker.Name))
	}
	return append(warnings, fmt.Sprintf("The Gateway needs a certificate in the Secret %s-tls, such as from cert-manager.", broker.Name))
}

// broker checks what was entered, field by field, and then all of it as the operator
// does.
func (in AccessInput) broker(namespace string) (*accessoperator.AccessBroker, error) {
	name := strings.TrimSpace(in.Name)
	if len(validation.IsDNS1035Label(name)) > 0 {
		return nil, wrong("name", "The name needs small letters, digits and -, begins with a letter, and has at most 63 of them.")
	}
	address := strings.TrimSuffix(strings.TrimSpace(in.Address), "/")
	if err := checkHost("address", address); err != nil {
		return nil, err
	}
	signsIn, err := in.SignIn.checked()
	if err != nil {
		return nil, err
	}
	broker := &accessoperator.AccessBroker{
		TypeMeta:   metav1.TypeMeta{APIVersion: policy.APIVersion, Kind: accessoperator.Kind},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels()},
		Spec:       accessoperator.Spec{Address: address, SignIn: *signsIn, SecretName: name},
	}
	if broker.Spec.Administrators, err = principals(signsIn.Name, in.Administrators); err != nil {
		return nil, err
	}
	if in.Route != nil {
		if broker.Spec.Route, err = in.Route.checked(); err != nil {
			return nil, err
		}
	}
	return broker, fieldOf(broker.Validate())
}

// checkHost keeps out what would mean something in a shell or a certificate.
func checkHost(name, address string) error {
	at, err := url.Parse(address)
	if err != nil || at.Scheme != "https" || at.User != nil || at.Path != "" || at.RawQuery != "" || at.Fragment != "" || at.Opaque != "" {
		return wrong(name, "The address begins with https:// and has only a host after it, such as https://access.example.com.")
	}
	if len(validation.IsDNS1123Subdomain(at.Hostname())) > 0 {
		return wrong(name, "The host of the address needs small letters, digits, - and dots.")
	}
	return nil
}

func (s SignIn) checked() (*accessoperator.SignIn, error) {
	made := &accessoperator.SignIn{Name: s.Provider, ClientID: strings.TrimSpace(s.ClientID), Require: map[string]string{}}
	domain, organization := strings.ToLower(strings.TrimSpace(s.Domain)), strings.TrimSpace(s.Organization)
	switch s.Provider {
	case "google":
		made.Issuer, made.ClientSecret = signin.Google, "GOOGLE_CLIENT_SECRET"
		if domain == "" {
			return nil, wrong("signIn.domain", "Enter the domain of your Google Workspace. Without it, every Google account could sign in.")
		}
		if organization != "" || len(s.Require) > 0 {
			return nil, wrong("signIn.organization", "Google has domains and no organizations, so leave this empty.")
		}
	case "oidc":
		made.Issuer, made.ClientSecret = strings.TrimSpace(s.Issuer), "OIDC_CLIENT_SECRET"
		maps.Copy(made.Require, s.Require)
		if organization != "" {
			made.Require["org_id"] = organization
		}
		if domain == "" && len(made.Require) == 0 {
			return nil, wrong("signIn.require", "Say whose people can sign in, by a claim that their ID tokens have, such as hd = example.com.")
		}
	case "github":
		return nil, wrong("signIn.provider", "A broker can't sign people in with GitHub, which has no OpenID Connect for people. Use Google or another provider that has it.")
	default:
		return nil, wrong("signIn.provider", "Choose google or oidc.")
	}
	if domain != "" {
		if len(validation.IsDNS1123Subdomain(domain)) > 0 {
			return nil, wrong("signIn.domain", "Enter a domain such as example.com.")
		}
		made.Require["hd"] = domain
	}
	return made, s.checkClient(made)
}

func (s SignIn) checkClient(made *accessoperator.SignIn) error {
	if made.ClientID == "" || !isLine(made.ClientID) {
		return wrong("signIn.clientId", "Enter the client ID that the provider gave you.")
	}
	secret := strings.TrimSpace(s.ClientSecret)
	if secret == "" {
		return wrong("signIn.clientSecret", "Enter the client secret that the provider gave you.")
	}
	if !isLine(secret) {
		return wrong("signIn.clientSecret", "The client secret is one line without spaces.")
	}
	for claim, value := range made.Require {
		if claim == "" || value == "" || !isLine(claim) || len(value) > maxText {
			return wrong("signIn.require", "Each claim needs a name and a value.")
		}
	}
	if err := (identity.Config{Issuer: made.Issuer, Audience: made.ClientID}).Validate(); err != nil {
		return wrong("signIn.issuer", "The issuer is an https address, such as https://login.example.com.")
	}
	if at, err := url.Parse(made.Issuer); err != nil || at.User != nil || at.RawQuery != "" || at.Fragment != "" || !isLine(made.Issuer) {
		return wrong("signIn.issuer", "The issuer is an https address without a password, a query or a fragment.")
	}
	return nil
}

// isLine is whether that is printed as it is, without a space.
func isLine(text string) bool {
	return len(text) <= maxText && !strings.ContainsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) })
}

func principals(provider string, emails []string) ([]policy.Principal, error) {
	if len(emails) == 0 || len(emails) > maxAdministrators {
		return nil, wrong("administrators", "Name at least one administrator, and at most %d.", maxAdministrators)
	}
	var all []policy.Principal
	for _, one := range emails {
		one = strings.TrimSpace(one)
		if !administrator.MatchString(one) || !isLine(one) {
			return nil, wrong("administrators", "%.100q is not one email address, such as ada@example.com.", one)
		}
		all = append(all, policy.Principal{Provider: provider, Claims: map[string]string{"email": one}})
	}
	return all, nil
}

func (r Route) checked() (*accessoperator.Route, error) {
	class := strings.TrimSpace(r.GatewayClassName)
	if len(validation.IsDNS1123Subdomain(class)) > 0 {
		return nil, wrong("route.gatewayClassName", "Enter the name of a gateway class of your cluster, such as envoy.")
	}
	if problems := apivalidation.ValidateAnnotations(r.Annotations, field.NewPath("annotation")); len(problems) > 0 {
		return nil, wrong("route.annotations", "An annotation is not one: %s", problems[0].Detail)
	}
	return &accessoperator.Route{GatewayClassName: class, Annotations: r.Annotations}, nil
}

// fieldOf says which field of the page a problem of the resource is about.
func fieldOf(err error) error {
	if err == nil {
		return nil
	}
	text, _, _ := strings.Cut(err.Error(), "\n")
	for _, one := range []struct{ of, field string }{
		{"metadata.name", "name"}, {"spec.address", "address"}, {"spec.signIn.require", "signIn.domain"}, {"spec.signIn", "signIn"},
		{"spec.administrators", "administrators"}, {"spec.route", "route"},
	} {
		if strings.HasPrefix(text, one.of) {
			return wrong(one.field, "%s", text)
		}
	}
	return wrong("", "%s", text)
}

// signingKey is as `telltale access signing-key create` makes it.
func signingKey() (string, error) {
	key, err := rsa.GenerateKey(rand.Reader, signingKeyBits)
	if err != nil {
		return "", err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), nil
}
