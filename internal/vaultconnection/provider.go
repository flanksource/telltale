// Package vaultconnection makes the secrets of an offline hub connections of commons-db,
// as connection://telltale-vault/<name>.
package vaultconnection

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/flanksource/commons-db/connection/crd"
	"github.com/flanksource/commons-db/connection/plugin"
	"github.com/flanksource/commons-db/types"

	"github.com/flanksource/telltale/pkg/vault/hub/client"
	"github.com/flanksource/telltale/pkg/vault/hub/secrets"
	"github.com/flanksource/telltale/pkg/vault/operation"
)

// Type is that of the connections.
const Type = "telltale-vault"

// Provider answers a host. It keeps no secret: each is read when a host asks for it, so
// that the hub decides and writes it down.
type Provider struct {
	hub    *client.Hub
	tokens map[string]Issue
}

var _ plugin.Provider = (*Provider)(nil)

func (p *Provider) Info() plugin.Info {
	return plugin.Info{Type: Type, Label: "Telltale vault", Icon: "vault"}
}

func entry(name, label string) plugin.Entry {
	return plugin.Entry{Ref: plugin.Reference{Type: Type, Name: name}.String(), Name: name, Type: Type, Label: label}
}

// List has the tokens of the settings, and the secrets that the hub's rules let this
// caller see. A secret whose name a token has cannot be reached, and is left out.
func (p *Provider) List(ctx context.Context, request plugin.ListRequest) (plugin.ListResponse, error) {
	var infos []secrets.Info
	if err := p.hub.Do(ctx, secrets.List, secrets.Ask{}, &infos); err != nil {
		return plugin.ListResponse{}, refusal(err)
	}
	all := []plugin.Entry{}
	for _, name := range slices.Sorted(maps.Keys(p.tokens)) {
		all = append(all, entry(name, name+" (a token of "+p.tokens[name].Secret+")"))
	}
	for _, info := range infos {
		if _, hidden := p.tokens[info.Name]; hidden {
			continue
		}
		// The name of a listed connection cannot have a /.
		made := entry(url.PathEscape(info.Name), info.Name)
		if at := slices.IndexFunc(info.Versions, func(v secrets.VersionInfo) bool { return v.Version == info.Active }); at >= 0 {
			made.UpdatedAt = info.Versions[at].Made
		}
		all = append(all, made)
	}
	return plugin.ListResponse{Items: slices.DeleteFunc(all, func(e plugin.Entry) bool {
		return request.Type != "" || len(request.Labels) > 0 || !strings.Contains(e.Name, request.Text) && !strings.Contains(e.Label, request.Text)
	})}, nil
}

// named is the name that a reference has on the hub: acme/database is that of
// connection://telltale-vault/acme/database, and of .../acme%2Fdatabase.
func named(reference plugin.Reference) (string, error) {
	name := reference.Name
	if reference.Child != "" {
		name += "/" + reference.Child
	}
	plain, err := url.PathUnescape(name)
	if err != nil {
		return "", plugin.Refuse(plugin.ReasonNotFound, "%s is not the name of a secret: %v", reference, err)
	}
	return plain, nil
}

func (p *Provider) Describe(ctx context.Context, reference plugin.Reference) (plugin.Entry, error) {
	name, err := named(reference)
	if err != nil {
		return plugin.Entry{}, err
	}
	listed, err := p.List(ctx, plugin.ListRequest{})
	if err != nil {
		return plugin.Entry{}, err
	}
	at := slices.IndexFunc(listed.Items, func(e plugin.Entry) bool { return e.Name == url.PathEscape(name) })
	if at < 0 {
		return plugin.Entry{}, plugin.Refuse(plugin.ReasonNotFound, "the hub lists no secret %s for this caller", name)
	}
	return listed.Items[at], nil
}

// Resolve has the value of a secret as the password, or a token with when it ends.
func (p *Provider) Resolve(ctx context.Context, reference plugin.Reference) (plugin.Resolved, error) {
	name, err := named(reference)
	if err != nil {
		return plugin.Resolved{}, err
	}
	if issue, ok := p.tokens[name]; ok {
		return p.issue(ctx, name, issue)
	}
	var value secrets.Value
	if err := p.hub.Do(ctx, secrets.Get, secrets.Ask{Name: name}, &value); err != nil {
		return plugin.Resolved{}, refusal(err)
	}
	defer clear(value.Value)
	if err := usable(name, value.Value); err != nil {
		return plugin.Resolved{}, err
	}
	return plugin.Resolved{Connection: password(string(value.Value))}, nil
}

func (p *Provider) issue(ctx context.Context, name string, issue Issue) (plugin.Resolved, error) {
	var token operation.Token
	if err := p.hub.Do(ctx, secrets.Issue, secrets.Ask{Name: issue.Secret, Input: issue.Input}, &token); err != nil {
		return plugin.Resolved{}, refusal(err)
	}
	if token.Token == "" || token.ExpiresAt.IsZero() {
		return plugin.Resolved{}, plugin.Refuse(plugin.ReasonUnavailable, "the hub gave no token that says when it ends for %s", name)
	}
	return plugin.Resolved{Connection: password(token.Token), Lease: &plugin.Lease{ExpiresAt: token.ExpiresAt}}, nil
}

func password(value string) crd.ConnectionSpec {
	return crd.ConnectionSpec{Type: Type, Password: types.EnvVar{ValueStatic: value}}
}

// usable refuses a value that would arrive as another one. JSON has text alone, and a
// host reads some texts as where a credential is: whoever may change a secret could
// have a host read one of its own with them.
func usable(name string, value []byte) error {
	text := strings.TrimSpace(string(value))
	switch {
	case text == "":
		return plugin.Refuse(plugin.ReasonUnsupported, "secret %s is empty", name)
	case !utf8.Valid(value):
		return plugin.Refuse(plugin.ReasonUnsupported, "secret %s is not text, which a connection has to be", name)
	}
	var read types.EnvVar
	if err := read.Scan(text); err != nil || read.ValueFrom != nil || strings.HasPrefix(text, "connection://") || strings.HasPrefix(text, "oidc://") {
		return plugin.Refuse(plugin.ReasonUnsupported, "secret %s is a reference to another secret, which the host would follow", name)
	}
	return nil
}

// refusal is an error of the hub or of the broker, for a host to act on.
func refusal(err error) error {
	if plugin.ReasonOf(err) != "" {
		return err
	}
	reason := plugin.ReasonUnavailable
	switch {
	case errors.Is(err, secrets.ErrNotFound):
		reason = plugin.ReasonNotFound
	case errors.Is(err, secrets.ErrRefused), errors.Is(err, client.ErrToken):
		reason = plugin.ReasonDenied
	}
	return plugin.Refuse(reason, "%v", err)
}
