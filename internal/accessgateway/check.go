package accessgateway

import (
	"cmp"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/flanksource/commons-db/connection/plugin"
	"github.com/flanksource/commons-db/models"
	"github.com/flanksource/commons-db/types"

	"github.com/flanksource/telltale/internal/accessresources"
	"github.com/flanksource/telltale/pkg/proxy/egress"
	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// Where a credential comes from, for the status.
const (
	fromNone       = "none"
	fromSecret     = "secret"
	fromConfigMap  = "configMap"
	fromOIDC       = "oidc"
	fromConnection = "connection"
	fromPlugin     = "plugin"
)

const referenceScheme = "connection://"

// value is one part of a connection that can be a reference.
type value struct {
	name string
	// open may be written in the resource, since it is no credential.
	open bool
	at   *string
}

// parts are what can be used of a connection. A property that is not among them is
// refused, since it would have no effect here.
type parts struct {
	values  []value
	headers []types.EnvVar
}

// known are the properties of an http connection beside those of values.
var known = []string{"tokenURL", "params", "scopes", "headers", "insecure_tls"}

// readParts has the values of model by their names, those first that are its credential.
// It copies what it lets change.
func readParts(model *models.Connection) (*parts, error) {
	properties := map[string]*string{}
	for name, text := range model.Properties {
		if text != "" {
			properties[name] = &text
		}
	}
	p := &parts{}
	take := func(name string, open bool) {
		if at := properties[name]; at != nil {
			p.values = append(p.values, value{name, open, at})
		}
	}
	take("bearer", false)
	if model.Password != "" {
		p.values = append(p.values, value{"password", false, &model.Password})
	}
	take("password", false)
	take("clientSecret", false)
	take("key", false)
	if model.Username != "" {
		p.values = append(p.values, value{"username", false, &model.Username})
	}
	for _, name := range []string{"username", "clientID", "cert", "ca"} {
		take(name, name != "username")
	}
	if model.Certificate != "" {
		p.values = append(p.values, value{"certificate", true, &model.Certificate})
	}
	if text := properties["headers"]; text != nil {
		if err := json.Unmarshal([]byte(*text), &p.headers); err != nil {
			return nil, errors.New("its headers are not a list of names and values")
		}
	}
	delete(properties, "model")
	for name := range properties {
		if model.Type != models.ConnectionTypeHTTP || !slices.Contains(known, name) && !slices.ContainsFunc(p.values, func(v value) bool { return v.name == name }) {
			return nil, fmt.Errorf("it has the property %s, which the gateway does not use", name)
		}
	}
	return p, nil
}

// usable refuses what no connection may have here, wherever it comes from.
func usable(model *models.Connection, p *parts) error {
	if !slices.Contains(egress.Types(), model.Type) {
		return fmt.Errorf("the gateway cannot authenticate a connection of type %s: use %s", model.Type, strings.Join(egress.Types(), ", "))
	}
	if insecure := model.Properties["insecure_tls"]; model.InsecureTLS || insecure != "" && insecure != "false" {
		return errInsecure
	}
	for _, header := range p.headers {
		if header.Name == "" || header.IsEmpty() {
			return errors.New("one of its headers has no name or no value")
		}
	}
	has := func(names ...string) bool {
		return slices.ContainsFunc(p.values, func(v value) bool { return slices.Contains(names, v.name) })
	}
	ways := 0
	for _, way := range [][]string{{"bearer"}, {"username", "password"}, {"clientID", "clientSecret"}} {
		if has(way...) {
			ways++
		}
	}
	switch {
	case ways > 1:
		return errors.New("it has more than one way to authenticate: keep one of bearer, username with password, and oauth")
	case model.Type != models.ConnectionTypeHTTP && (model.Username != "" || model.Certificate != ""):
		return fmt.Errorf("a connection of type %s has a password or token alone here", model.Type)
	case model.Type != models.ConnectionTypeHTTP && model.Password == "":
		return errors.New("it has no credential")
	case has("clientID", "clientSecret"):
		if !has("clientID") || !has("clientSecret") || model.Properties["tokenURL"] == "" {
			return errors.New("its oauth needs a clientID, a clientSecret and a tokenURL")
		}
		if err := policy.UpstreamAddress(model.Properties["tokenURL"]); err != nil {
			return fmt.Errorf("its oauth.tokenURL: %w", err)
		}
	}
	return nil
}

var errInsecure = errors.New("it skips the check of the service's certificate, which a gateway never does: give the certificate authority in tls.ca")

// addressOf is what the credentials of a connection are for.
func addressOf(model *models.Connection) (*url.URL, error) {
	raw := model.URL
	if raw == "" && slices.Contains(egress.Types(), model.Type) {
		raw = egress.Address(model.Type)
	}
	if raw == "" {
		return nil, errors.New("it has no url")
	}
	if err := policy.UpstreamAddress(raw); err != nil {
		return nil, fmt.Errorf("its url: %w", err)
	}
	at, err := url.Parse(raw)
	if err != nil || at.RawQuery != "" || !plainPath(at) {
		return nil, errors.New("its url must have a plain path and no query")
	}
	return at, nil
}

// check is what can be told of a Connection resource before its credential is needed:
// its address, and where the credential comes from. Its errors have no value of the
// connection and no address of a secret.
func (c *Connections) check(one accessresources.Connection) (at *url.URL, source string, err error) {
	source = fromNone
	if one.Err != nil {
		return nil, source, one.Err
	}
	if len(one.Spec.Secrets) > 0 {
		return nil, source, errors.New("it has secrets beside its own credential, which the gateway does not use")
	}
	if one.Spec.HTTP != nil && one.Spec.HTTP.TLS.InsecureSkipVerify {
		return nil, source, errInsecure
	}
	p, err := readParts(&one.Model)
	if err != nil {
		return nil, source, err
	}
	var errs []error
	refer := func(name, text string, open bool) {
		from, err := c.sourceOf(text)
		if errors.Is(err, errLiteral) && open {
			return
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		} else if source == fromNone && !open {
			source = from
		}
	}
	for _, v := range p.values {
		refer(v.name, *v.at, v.open)
	}
	for _, header := range p.headers {
		refer("header "+header.Name, header.String(), false)
	}
	at, err = addressOf(&one.Model)
	return at, source, errors.Join(append(errs, usable(&one.Model, p), err)...)
}

var errLiteral = errors.New("a literal value would be stored in the resource: use valueFrom")

// sourceOf is where a value comes from. It refuses what the gateway may not read.
func (c *Connections) sourceOf(text string) (string, error) {
	if strings.HasPrefix(text, referenceScheme) {
		if _, owned := c.Plugins.Owns(text); !owned {
			return "", errors.New("it names a connection that no plugin of the gateway has; one of a namespace cannot be named")
		}
		return fromConnection, nil
	}
	var read types.EnvVar
	if err := read.Scan(text); err != nil {
		return "", errors.New("its reference cannot be read")
	}
	switch from := read.ValueFrom; {
	case from == nil:
		return "", errLiteral
	case from.SecretKeyRef != nil && from.SecretKeyRef.Name != "" && from.SecretKeyRef.Key != "":
		return fromSecret, nil
	case from.ConfigMapKeyRef != nil && from.ConfigMapKeyRef.Name != "" && from.ConfigMapKeyRef.Key != "":
		return fromConfigMap, nil
	case from.OIDC != nil:
		return fromOIDC, c.checkExchange(from.OIDC)
	}
	return "", errors.New("the gateway reads secretKeyRef, configMapKeyRef, oidc and connection alone")
}

// checkExchange lets the gateway's token go to its broker, which is its only audience,
// and nowhere else.
func (c *Connections) checkExchange(source *types.OIDCSource) error {
	if err := source.Validate(); err != nil {
		return err
	}
	identity, target := source.Identity.ServiceAccount, source.Exchange
	if target == nil || identity == nil || identity.TokenFile == "" {
		return fmt.Errorf("the gateway exchanges a token file of %s with the access broker alone", c.Tokens)
	}
	if _, err := c.tokenFile(identity.TokenFile); err != nil {
		return err
	}
	if target.ClientID != "" || target.ClientSecretRef != nil {
		return errors.New("the access broker takes no clientID or clientSecretRef")
	}
	if at := cmp.Or(target.Issuer, target.TokenURL); at != c.Broker && !strings.HasPrefix(at, c.Broker+"/") || target.Issuer != "" && target.Issuer != c.Broker {
		return fmt.Errorf("the gateway's token is for %s, and is exchanged nowhere else", c.Broker)
	}
	return nil
}

// tokenFile is the path of a file under Tokens.
func (c *Connections) tokenFile(name string) (string, error) {
	below, err := filepath.Rel(c.Tokens, name)
	if err != nil || !filepath.IsAbs(name) || !filepath.IsLocal(below) || below == "." {
		return "", fmt.Errorf("its tokenFile is not in %s", c.Tokens)
	}
	return below, nil
}

// plainPath is whether everybody reads the path of an address in the same way.
func plainPath(at *url.URL) bool {
	written := at.EscapedPath()
	return written == "" || !strings.Contains(written, "%") && path.Clean(written) == cmp.Or(strings.TrimSuffix(written, "/"), "/")
}

// within is whether an address is base or below it.
func within(at, base *url.URL) bool {
	if at.Scheme != base.Scheme || !strings.EqualFold(at.Hostname(), base.Hostname()) || port(at) != port(base) {
		return false
	}
	below, under := strings.CutPrefix(at.EscapedPath(), strings.TrimSuffix(base.EscapedPath(), "/"))
	return under && (below == "" || strings.HasPrefix(below, "/"))
}

func port(at *url.URL) string {
	return cmp.Or(at.Port(), map[string]string{"https": "443", "http": "80"}[at.Scheme])
}

// lastPart is the name that roles know the connection of a reference by.
func lastPart(reference plugin.Reference) string { return cmp.Or(reference.Child, reference.Name) }
