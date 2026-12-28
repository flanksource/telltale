package access

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/access/ai"
	"github.com/flanksource/telltale/pkg/access/aws"
	"github.com/flanksource/telltale/pkg/access/cloudflare"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/gcp"
	"github.com/flanksource/telltale/pkg/access/github"
	"github.com/flanksource/telltale/pkg/access/http"
	"github.com/flanksource/telltale/pkg/access/kubernetes"
	"github.com/flanksource/telltale/pkg/access/mcp"
	"github.com/flanksource/telltale/pkg/access/oidc"
)

// Target is what a role opens: exactly one of its fields, each named as
// commons-db's ConnectionSpec names its type.
type Target struct {
	GitHub     *github.Role     `json:"github,omitempty" clicky:"title=GitHub,desc=GitHub App tokens or membership for the person's own account"`
	AWS        *aws.Role        `json:"aws,omitempty" clicky:"title=AWS,desc=An IAM role that trusts telltale's tokens"`
	GCP        *gcp.Role        `json:"gcp,omitempty" clicky:"title=GCP,desc=IAM roles for the person's own account or a service account"`
	Kubernetes *kubernetes.Role `json:"kubernetes,omitempty" clicky:"title=Kubernetes,desc=A cluster that trusts telltale's tokens"`
	Anthropic  *ai.Role         `json:"anthropic,omitempty" clicky:"title=Anthropic,desc=Claude models"`
	OpenAI     *ai.Role         `json:"openai,omitempty" clicky:"title=OpenAI,desc=OpenAI models"`
	Cloudflare *cloudflare.Role `json:"cloudflare,omitempty" clicky:"title=Cloudflare,desc=Cloudflare's API"`
	MCP        *mcp.Role        `json:"mcp,omitempty" clicky:"title=MCP server,desc=Tools of an MCP server"`
	HTTP       *http.Role       `json:"http,omitempty" clicky:"title=HTTP,desc=Any other HTTPS API"`
	OIDC       *oidc.Role       `json:"oidc,omitempty" clicky:"title=OIDC,desc=Anything else that trusts telltale's tokens or swaps them for its own"`
}

// kind is a type of target. Adding one means a package, a field of Target and a
// line in kinds.
type kind struct {
	// name is the prefix of its Cedar actions.
	name string
	// field is its name in Target, and in credentials.
	field string
	// of is its role in a Target, or nil when that has none.
	of func(*Target) credential.Role
	// installer is how a command gets its credentials.
	installer credential.Installer
	// gated is whether a gateway opens it, and not the broker.
	gated bool
	// token is whether what it gives away is one token, as the field "token" of its
	// data.
	token bool
}

// kinds are all types of target, in the order of Target's fields.
var kinds = []kind{
	{github.Type, github.Type, func(t *Target) credential.Role { return present(t.GitHub) }, github.Installer{}, false, true},
	{aws.Type, aws.Type, func(t *Target) credential.Role { return present(t.AWS) }, aws.Installer{}, false, false},
	{gcp.Type, gcp.Type, func(t *Target) credential.Role { return present(t.GCP) }, gcp.Installer{}, false, true},
	{kubernetes.Type, kubernetes.Field, func(t *Target) credential.Role { return present(t.Kubernetes) }, kubernetes.Installer{}, false, true},
	{ai.Anthropic, ai.Anthropic, func(t *Target) credential.Role { return present(t.Anthropic) }, ai.AnthropicInstaller{}, true, false},
	{ai.OpenAI, ai.OpenAI, func(t *Target) credential.Role { return present(t.OpenAI) }, ai.OpenAIInstaller{}, true, false},
	{cloudflare.Type, cloudflare.Type, func(t *Target) credential.Role { return present(t.Cloudflare) }, cloudflare.Installer{}, true, false},
	{mcp.Type, mcp.Type, func(t *Target) credential.Role { return present(t.MCP) }, mcp.Installer(), true, false},
	{http.Type, http.Type, func(t *Target) credential.Role { return present(t.HTTP) }, http.Installer(), true, false},
	{oidc.Type, oidc.Type, func(t *Target) credential.Role { return present(t.OIDC) }, oidc.Installer{}, false, true},
}

// present keeps a nil pointer from becoming a role that is not nil.
func present[P interface {
	*T
	credential.Role
}, T any](value P) credential.Role {
	if value == nil {
		return nil
	}
	return value
}

// Chosen is the one role there is, and the name of its type.
func (t *Target) Chosen() (string, credential.Role, error) {
	var names []string
	var found credential.Role
	for _, kind := range kinds {
		if value := kind.of(t); value != nil {
			names, found = append(names, kind.name), value
		}
	}
	switch len(names) {
	case 1:
		return names[0], found, nil
	case 0:
		return "", nil, errors.New("it opens nothing: set one target, such as github or aws")
	}
	return "", nil, fmt.Errorf("it opens %s: set one target, and make a role for each", strings.Join(names, " and "))
}

// OneToken reports whether the credential that a role gives away is a single token,
// which Token reads.
func (t *Target) OneToken() bool {
	return slices.ContainsFunc(kinds, func(kind kind) bool { return kind.token && kind.of(t) != nil })
}

// Token is that of a credential which is a single one. Its error holds nothing of it.
func Token(issued credential.Issued) (string, error) {
	if !slices.ContainsFunc(kinds, func(kind kind) bool { return kind.token && kind.field == issued.Type }) {
		return "", fmt.Errorf("a credential of type %s is not one token", issued.Type)
	}
	made, err := credential.Read[struct {
		Token string `json:"token"`
	}](issued)
	if err == nil && made.Token == "" {
		err = fmt.Errorf("the credential of %s has no token", issued.Role)
	}
	return made.Token, err
}

// Installer is how a command gets credentials of a type.
func Installer(name string) (credential.Installer, error) {
	at := slices.IndexFunc(kinds, func(kind kind) bool { return kind.field == name })
	if at < 0 {
		return nil, fmt.Errorf("this telltale does not know how to use a credential of type %q: update it", name)
	}
	return kinds[at].installer, nil
}

// Type tells people about a type of target.
type Type struct {
	Name string `json:"type" pretty:"label=Type"`
	// Access is the way that opens it today.
	Access  credential.Access `json:"access" pretty:"label=Access"`
	Gives   string            `json:"gives" pretty:"label=A command gets"`
	Several string            `json:"several" pretty:"label=Several roles at once"`
}

// Types are all of them.
func Types() []Type {
	types := make([]Type, len(kinds))
	for i, kind := range kinds {
		usage := kind.installer.Usage()
		types[i] = Type{Name: kind.name, Access: credential.Install, Gives: usage.Gives, Several: usage.Several}
		if kind.gated {
			types[i].Access = credential.RemoteProxy
		}
	}
	return types
}
