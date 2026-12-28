package accessgateway

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/flanksource/commons-db/connection/plugin"
	dbcontext "github.com/flanksource/commons-db/context"
	"github.com/flanksource/commons-db/models"
	"github.com/flanksource/commons-db/secret/keeper/oidcissuer"
	"github.com/flanksource/commons-db/types"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/flanksource/telltale/pkg/access/gateway"
	"github.com/flanksource/telltale/pkg/proxy/egress/connections"
	"github.com/flanksource/telltale/pkg/proxy/reach"
)

// said is an error whose text has no secret, so that it can be written down as it is.
type said struct{ error }

func says(err error) error { return said{err} }

// resolving reads the credentials of one connection.
type resolving struct {
	*Connections
	*last
	ctx context.Context
	got loaded
}

// last is the client of the lookup before, which goes on with its open connections for as
// long as the TLS settings are the same.
type last struct {
	settings reach.TLS
	client   http.RoundTripper
}

// load is a connection with its credentials, read now. reference is set for one that a
// plugin has as a whole.
func (c *Connections) load(ctx context.Context, model models.Connection, reference *plugin.Reference, before *last) (*loaded, error) {
	r := &resolving{Connections: c, last: before, ctx: ctx}
	if reference != nil {
		given, err := r.ask(*reference)
		if err != nil {
			return nil, err
		}
		model = *given
	}
	model.Properties = maps.Clone(model.Properties)
	p, err := readParts(&model)
	if err == nil {
		err = usable(&model, p)
	}
	if err == nil {
		r.got.address, err = addressOf(&model)
	}
	if err != nil {
		return nil, says(err)
	}
	if err := r.fill(&model, p, reference != nil); err != nil {
		return nil, err
	}
	if err := r.connect(&model); err != nil {
		return nil, err
	}
	return &r.got, nil
}

// fill puts the values in place of references. A plugin's connection has them already.
func (r *resolving) fill(model *models.Connection, p *parts, given bool) error {
	read := func(name, text string) (string, error) {
		if !given {
			var err error
			if text, err = r.read(model.Namespace, text); err != nil {
				return "", err
			}
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return "", says(fmt.Errorf("its %s is empty", name))
		}
		// commons-db reads values once more. Whoever may change a secret must not be able
		// to have it read another.
		if again := (types.EnvVar{}); again.Scan(text) != nil || again.ValueFrom != nil || strings.HasPrefix(text, referenceScheme) {
			return "", says(fmt.Errorf("its %s is a reference to another secret, which is not followed", name))
		}
		return text, nil
	}
	for _, v := range p.values {
		text, err := read(v.name, *v.at)
		if err != nil {
			return err
		}
		if *v.at = text; v.at != &model.Password && v.at != &model.Username && v.at != &model.Certificate {
			model.Properties[v.name] = text
		}
	}
	for i, header := range p.headers {
		text, err := read("header "+header.Name, header.String())
		if err != nil {
			return err
		}
		p.headers[i] = types.EnvVar{Name: header.Name, ValueStatic: text}
	}
	if len(p.headers) > 0 {
		text, err := json.Marshal(p.headers)
		if err != nil {
			return says(errors.New("its headers cannot be written"))
		}
		model.Properties["headers"] = string(text)
	}
	return nil
}

// read is what one reference stands for.
func (r *resolving) read(namespace, text string) (string, error) {
	from, err := r.sourceOf(text)
	if errors.Is(err, errLiteral) {
		return text, nil // check lets only those that are no credential be literal
	}
	if err != nil {
		return "", says(err)
	}
	switch from {
	case fromConnection:
		reference, _ := plugin.ParseReference(text)
		given, err := r.ask(reference)
		if err != nil {
			return "", err
		}
		value := cmp.Or(given.Password, given.Properties["password"], given.Properties["bearer"])
		if value == "" {
			return "", says(errors.New("the connection that its plugin gave has no password or token"))
		}
		return value, nil
	case fromOIDC:
		return r.exchange(text)
	}
	r.got.endless = true
	// commons-db keeps values by itself. One that is kept for no time at all is read now,
	// so that a changed secret counts once this gateway asks for it again.
	value, err := dbcontext.NewContext(r.ctx).WithLocalKubernetes(r.Cluster).WithSecretTTL(time.Nanosecond).GetEnvStringFromCache(text, namespace)
	if err != nil {
		return "", fmt.Errorf("its %s: %w", from, err)
	}
	return value, nil
}

// ask is the connection that a plugin has for a reference.
func (r *resolving) ask(reference plugin.Reference) (*models.Connection, error) {
	given, err := r.Plugins.Resolve(r.ctx, reference)
	if err != nil {
		return nil, fmt.Errorf("its plugin %s: %w", reference.Type, err)
	}
	if given.ExpiresAt == nil || given.ExpiresAt.IsZero() {
		r.got.endless = true
	} else {
		r.ends(*given.ExpiresAt)
	}
	return given, nil
}

func (r *resolving) ends(at time.Time) {
	if r.got.end.IsZero() || at.Before(r.got.end) {
		r.got.end = at
	}
}

// exchange has the broker give a token for the gateway's own. commons-db would do it with
// a client of its own, that this gateway cannot tell what to reach.
func (r *resolving) exchange(text string) (string, error) {
	var read types.EnvVar
	if err := read.Scan(text); err != nil {
		return "", says(errors.New("its oidc cannot be read"))
	}
	source := read.ValueFrom.OIDC
	client, err := r.asking()
	if err != nil {
		return "", err
	}
	broker, err := oidcissuer.New(oidcissuer.Options{
		Issuer: cmp.Or(source.Exchange.Issuer, source.Exchange.TokenURL), TokenURL: source.Exchange.TokenURL, Scopes: source.Exchange.Scopes, Client: client,
		Exchange: func(context.Context) (string, error) { return r.token(source.Identity.ServiceAccount.TokenFile) },
	})
	if err != nil {
		return "", says(err)
	}
	// Its errors have the code of the answer and nothing else of it.
	token, err := broker.AccessToken(r.ctx, source.Exchange.Audience)
	if err != nil {
		return "", says(fmt.Errorf("its exchange with the access broker: %w", err))
	}
	r.ends(token.ExpiresAt)
	return token.Value, nil
}

// asking is a client for lookups, which has nothing of the connection's own TLS.
func (c *Connections) asking() (*http.Client, error) {
	transport, err := c.plain()
	if err != nil {
		return nil, says(err)
	}
	return &http.Client{Transport: transport, Timeout: loading, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

const largestToken = 64 << 10

// token reads a token of this pod. A link that leads out of the directory is an error.
func (c *Connections) token(name string) (string, error) {
	below, err := c.tokenFile(name)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(c.Tokens)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	file, err := root.Open(below)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, largestToken))
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if _, _, err := jwt.NewParser().ParseUnverified(token, jwt.MapClaims{}); err != nil {
		return "", errors.New("its tokenFile has no JWT")
	}
	return token, nil
}

// connect makes the transport of a connection whose references are values. Its TLS goes
// into the client, since commons-db can only put it into one of Go's own.
func (r *resolving) connect(model *models.Connection) error {
	of := model.Properties
	settings := reach.TLS{CA: cmp.Or(of["ca"], model.Certificate), Cert: of["cert"], Key: of["key"]}
	if r.Away && settings != (reach.TLS{}) {
		return says(errors.New("it has a certificate of its own, which a gateway outside the cluster cannot use"))
	}
	if r.client == nil || r.settings != settings {
		client, err := r.Client(settings)
		if err != nil {
			return says(errors.New("its tls has a certificate or key that cannot be used"))
		}
		*r.last = last{settings, client}
	}
	var err error
	if of["clientID"] != "" {
		if of["bearer"], err = r.authorize(of); err != nil {
			return err
		}
	}
	for _, used := range []string{"ca", "cert", "key", "clientID", "clientSecret", "tokenURL", "params", "scopes", "insecure_tls"} {
		delete(of, used)
	}
	model.Certificate = ""
	if r.Away {
		r.got.header, err = headerOf(r.ctx, *model, r.got.address)
		return err
	}
	ctx := dbcontext.NewContext(r.ctx).WithHTTPTransport(r.client)
	if r.got.transport, err = connections.Authenticated(ctx, *model, nil); err != nil {
		// commons-db could quote a value.
		return says(errors.New("commons-db cannot use it as it is"))
	}
	return nil
}

// authorize asks the token endpoint of an oauth connection.
func (r *resolving) authorize(of map[string]string) (string, error) {
	config := clientcredentials.Config{ClientID: of["clientID"], ClientSecret: of["clientSecret"], TokenURL: of["tokenURL"], EndpointParams: url.Values{}}
	if of["scopes"] != "" {
		config.Scopes = strings.Split(of["scopes"], ",")
	}
	if of["params"] != "" {
		var params map[string]string
		if err := json.Unmarshal([]byte(of["params"]), &params); err != nil {
			return "", says(errors.New("its oauth.params are not names and texts"))
		}
		for name, text := range params {
			config.EndpointParams.Set(name, text)
		}
	}
	client, err := r.asking()
	if err != nil {
		return "", err
	}
	token, err := config.Token(context.WithValue(r.ctx, oauth2.HTTPClient, client))
	if err != nil {
		return "", fmt.Errorf("its oauth token endpoint: %w", err)
	}
	if token.Expiry.IsZero() {
		r.got.endless = true
	} else {
		r.ends(token.Expiry)
	}
	return token.AccessToken, nil
}

const nothingSent = ", so nothing was sent"

// failure says why a connection has no credential now. The text of err can have a value
// or the address of a secret, so only what is known to have neither is used.
func failure(name string, err error) *gateway.Failure {
	away := func(status int, told, why string) *gateway.Failure {
		return &gateway.Failure{Status: status, Told: told + nothingSent, Err: fmt.Errorf("not sent: the credential of the connection %s: %s", name, why)}
	}
	if spoken, is := errors.AsType[said](err); is {
		return away(http.StatusServiceUnavailable, "the credential for this role cannot be had now", spoken.Error())
	}
	if refused, is := errors.AsType[*plugin.Error](err); is {
		why := "its plugin answered " + reasonOf(refused)
		switch refused.Reason {
		case plugin.ReasonApprovalRequired:
			told := "somebody has to approve the use of the credential for this role first"
			if at, err := url.Parse(refused.URL); err == nil && at.Scheme == "https" && at.Host != "" && at.User == nil {
				told += ", at " + at.String()
			}
			return away(http.StatusServiceUnavailable, told, why)
		case plugin.ReasonDenied, plugin.ReasonNotFound, plugin.ReasonUnsupported:
			return away(http.StatusBadGateway, "the source of the credential for this role refuses it to the gateway", why)
		}
		return away(http.StatusServiceUnavailable, "the source of the credential for this role is away", why)
	}
	why := "its source did not give it"
	if answered, is := errors.AsType[*oauth2.RetrieveError](err); is && answered.Response != nil {
		why = fmt.Sprintf("its oauth token endpoint answered with status %d", answered.Response.StatusCode)
	} else if reason := apierrors.ReasonForError(err); reason != "" {
		why = "Kubernetes answered " + string(reason)
	} else if errors.Is(err, context.DeadlineExceeded) {
		why = "its source did not answer in time"
	}
	return away(http.StatusServiceUnavailable, "the source of the credential for this role is away", why)
}

// reasonOf is a reason of the protocol, and not a text that a plugin made up.
func reasonOf(refused *plugin.Error) string {
	switch refused.Reason {
	case plugin.ReasonNotFound, plugin.ReasonAuthRequired, plugin.ReasonApprovalRequired, plugin.ReasonDenied, plugin.ReasonUnavailable, plugin.ReasonUnsupported:
		return string(refused.Reason)
	}
	return "with an unknown reason"
}
