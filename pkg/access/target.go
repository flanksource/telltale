package access

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/policy"
)

// Target is what a role opens: exactly one of its fields, each named as
// commons-db's ConnectionSpec names its type.
type Target struct {
	GitHub     *GitHub     `json:"github,omitempty" clicky:"title=GitHub,desc=GitHub App tokens or membership for the person's own account"`
	AWS        *AWS        `json:"aws,omitempty" clicky:"title=AWS,desc=An IAM role that trusts telltale's tokens"`
	GCP        *GCP        `json:"gcp,omitempty" clicky:"title=GCP,desc=IAM roles for the person's own account or a service account"`
	Kubernetes *Kubernetes `json:"kubernetes,omitempty" clicky:"title=Kubernetes,desc=A cluster that trusts telltale's tokens"`
	Anthropic  *AI         `json:"anthropic,omitempty" clicky:"title=Anthropic,desc=Claude models"`
	OpenAI     *AI         `json:"openai,omitempty" clicky:"title=OpenAI,desc=OpenAI models"`
	Cloudflare *Cloudflare `json:"cloudflare,omitempty" clicky:"title=Cloudflare,desc=Cloudflare's API"`
	MCP        *MCP        `json:"mcp,omitempty" clicky:"title=MCP server,desc=Tools of an MCP server"`
	HTTP       *HTTP       `json:"http,omitempty" clicky:"title=HTTP,desc=Any other HTTPS API"`
}

// target is what each type of target knows of itself. Adding a type means a
// field of Target, its struct with these, and a line in kinds.
type target interface {
	validate() error
	// access are the ways it can reach a tool. None means that it elevates the
	// person's own account, so that there is nothing to deliver.
	access() []Access
	// powerful says why a role on it has to be marked privileged, if it does.
	powerful() string
}

var (
	proxies   = []Access{RemoteProxy, LocalProxy}
	installs  = []Access{Install, InstallAuto}
	anyAccess = slices.Concat(proxies, installs)
	// A stored secret must not reach a laptop, not even its agent.
	remoteOnly = []Access{RemoteProxy}
)

// kind is a type of target: the prefix of its Cedar actions, and its value in
// a Target, which is nil when a role does not have it.
type kind struct {
	name string
	of   func(*Target) target
}

// kinds are all types of target, in the order of Target's fields.
var kinds = []kind{
	{"github", func(t *Target) target { return present(t.GitHub) }},
	{"aws", func(t *Target) target { return present(t.AWS) }},
	{"gcp", func(t *Target) target { return present(t.GCP) }},
	{"k8s", func(t *Target) target { return present(t.Kubernetes) }},
	{"anthropic", func(t *Target) target { return present(t.Anthropic) }},
	{"openai", func(t *Target) target { return present(t.OpenAI) }},
	{"cloudflare", func(t *Target) target { return present(t.Cloudflare) }},
	{"mcp", func(t *Target) target { return present(t.MCP) }},
	{"http", func(t *Target) target { return present(t.HTTP) }},
}

// present keeps a nil pointer from becoming a target that is not nil.
func present[P interface {
	*T
	target
}, T any](value P) target {
	if value == nil {
		return nil
	}
	return value
}

// chosen is the one target there is, and its kind.
func (t *Target) chosen() (string, target, error) {
	var names []string
	var found target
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

func count(present ...bool) (n int) {
	for _, there := range present {
		if there {
			n++
		}
	}
	return n
}

// blank reports the names of required fields that are empty.
func blank(fields ...string) error {
	var errs []error
	for i := 0; i < len(fields); i += 2 {
		if strings.TrimSpace(fields[i+1]) == "" {
			errs = append(errs, fmt.Errorf("%s is required", fields[i]))
		}
	}
	return errors.Join(errs...)
}

// listed refuses a list that is empty, or has an entry that valid refuses.
func listed(field string, values []string, valid func(string) bool, want string) error {
	if len(values) == 0 {
		return fmt.Errorf("%s is required: name each, since leaving it out must not mean all", field)
	}
	for _, value := range values {
		if !valid(value) {
			return fmt.Errorf("%s: %q is not %s", field, value, want)
		}
	}
	return nil
}

func glob(value string) bool {
	_, err := path.Match(value, "")
	return err == nil && strings.TrimSpace(value) != ""
}

// GitHub opens repositories with a GitHub App's tokens, or raises the person's
// own account for as long as the grant lasts.
type GitHub struct {
	App     *GitHubApp     `json:"app,omitempty" clicky:"title=App,desc=Short-lived tokens of a GitHub App"`
	Team    *GitHubTeam    `json:"team,omitempty" clicky:"title=Team,desc=Membership of a team"`
	OrgRole *GitHubOrgRole `json:"orgRole,omitempty" clicky:"title=Organization role,desc=A role in the organization"`
}

type GitHubApp struct {
	Credential   string            `json:"credential" clicky:"required,title=Credential,desc=Name of the App's credential in the broker"`
	Repositories []string          `json:"repositories" clicky:"required,title=Repositories,desc=Repository names without the owner"`
	Permissions  map[string]string `json:"permissions" clicky:"required,title=Permissions,desc=GitHub App permissions such as contents: read"`
}

type GitHubTeam struct {
	Org  string `json:"org" clicky:"required,title=Organization"`
	Team string `json:"team" clicky:"required,title=Team,desc=Slug of the team"`
}

type GitHubOrgRole struct {
	Org  string `json:"org" clicky:"required,title=Organization"`
	Role string `json:"role" clicky:"required,title=Role,desc=admin makes the person an owner"`
}

var (
	repositoryName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	permissionName = regexp.MustCompile(`^[a-z][a-z_]*$`)
)

func (g *GitHub) validate() error {
	if count(g.App != nil, g.Team != nil, g.OrgRole != nil) != 1 {
		return errors.New("set exactly one of app, team or orgRole")
	}
	switch {
	case g.Team != nil:
		return blank("team.org", g.Team.Org, "team.team", g.Team.Team)
	case g.OrgRole != nil:
		return errors.Join(blank("orgRole.org", g.OrgRole.Org), known("orgRole.role", g.OrgRole.Role, "admin"))
	}
	errs := []error{blank("app.credential", g.App.Credential),
		listed("app.repositories", g.App.Repositories, repositoryName.MatchString, "a repository name without its owner")}
	if len(g.App.Permissions) == 0 {
		errs = append(errs, errors.New("app.permissions is required: name each, since leaving it out must not mean all"))
	}
	for name, level := range g.App.Permissions {
		if !permissionName.MatchString(name) {
			errs = append(errs, fmt.Errorf("app.permissions: %q is not a permission, such as pull_requests", name))
		}
		errs = append(errs, known("app.permissions."+name, level, "read", "write", "admin"))
	}
	return errors.Join(errs...)
}

func (g *GitHub) access() []Access {
	if g.App != nil {
		return anyAccess
	}
	return nil
}

func (g *GitHub) powerful() string {
	if g.OrgRole != nil {
		return "it makes somebody an owner of the organization"
	}
	if g.App != nil && g.App.Permissions["administration"] == "write" {
		return "it can administer repositories"
	}
	return ""
}

// AWS is an IAM role, assumed with a token that telltale signs.
type AWS struct {
	Role          string `json:"role" clicky:"required,title=Role,desc=ARN of the IAM role"`
	Region        string `json:"region" clicky:"required,title=Region"`
	SessionPolicy string `json:"sessionPolicy,omitempty" clicky:"title=Session policy,desc=IAM policy as JSON that limits the session further"`
}

var (
	roleARN    = regexp.MustCompile(`^arn:aws[a-z-]*:iam::[0-9]{12}:role/[\w+=,.@/-]+$`)
	regionName = regexp.MustCompile(`^[a-z]+(-[a-z]+)+-[0-9]+$`)
)

func (a *AWS) validate() error {
	var errs []error
	if !roleARN.MatchString(a.Role) {
		errs = append(errs, fmt.Errorf("role %q is not the ARN of an IAM role", a.Role))
	}
	return errors.Join(append(errs, a.Assumable())...)
}

// Assumable refuses a role that no session can be made of: its region is part of
// the address that is asked for one.
func (a *AWS) Assumable() error {
	var errs []error
	if err := blank("region", a.Region); err != nil {
		errs = append(errs, err)
	} else if !regionName.MatchString(a.Region) {
		errs = append(errs, fmt.Errorf("region %q is not one of AWS, such as eu-west-1", a.Region))
	}
	if a.SessionPolicy != "" {
		_, _, err := a.Session()
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// Session is the session policy, and the statements in it.
func (a *AWS) Session() (document map[string]jsontext.Value, statements []jsontext.Value, err error) {
	written := jsontext.Value(a.SessionPolicy)
	if !written.IsValid() {
		return nil, nil, errors.New("sessionPolicy is not JSON")
	}
	if err := json.Unmarshal(written, &document); err != nil || document == nil {
		return nil, nil, errors.New("sessionPolicy must be an object")
	}
	switch statement := document["Statement"]; statement.Kind() {
	case '[':
		if err := json.Unmarshal(statement, &statements); err != nil {
			return nil, nil, fmt.Errorf("sessionPolicy: %w", err)
		}
	case '{':
		statements = []jsontext.Value{statement}
	}
	if len(statements) == 0 {
		return nil, nil, errors.New("sessionPolicy has no Statement")
	}
	for i, statement := range statements {
		if err := checkStatement(statement); err != nil {
			return nil, nil, fmt.Errorf("sessionPolicy: Statement[%d] %w", i, err)
		}
	}
	return document, statements, nil
}

// checkStatement refuses what AWS would, once somebody has their grant.
func checkStatement(text jsontext.Value) error {
	var statement map[string]jsontext.Value
	if err := json.Unmarshal(text, &statement); err != nil || statement == nil {
		return errors.New("must be an object")
	}
	var effect string
	if err := json.Unmarshal(statement["Effect"], &effect); err != nil || effect != "Allow" && effect != "Deny" {
		return errors.New("is not usable: its Effect must be Allow or Deny")
	}
	for _, name := range []string{"Action", "Resource"} {
		if count(statement[name] != nil, statement["Not"+name] != nil) != 1 {
			return fmt.Errorf("is not usable: it needs either %s or Not%s", name, name)
		}
	}
	if statement["Principal"] != nil || statement["NotPrincipal"] != nil {
		return errors.New("is not usable: a session policy cannot have a Principal")
	}
	return nil
}

func (a *AWS) access() []Access { return anyAccess }

func (a *AWS) powerful() string { return "" }

// GCP gives IAM roles to the person's own account, with a condition that ends
// them, or opens a service account.
type GCP struct {
	Project        string             `json:"project,omitempty" clicky:"title=Project"`
	Folder         string             `json:"folder,omitempty" clicky:"title=Folder,desc=Number of the folder"`
	Organization   string             `json:"organization,omitempty" clicky:"title=Organization,desc=Number of the organization"`
	Roles          []string           `json:"roles,omitempty" clicky:"title=Roles,desc=Predefined or custom IAM roles for the person's own account"`
	ServiceAccount *GCPServiceAccount `json:"serviceAccount,omitempty" clicky:"title=Service account,desc=Short-lived tokens of a service account"`
}

type GCPServiceAccount struct {
	Email  string   `json:"email" clicky:"required,title=Email"`
	Scopes []string `json:"scopes" clicky:"required,title=Scopes,desc=OAuth scopes of its tokens"`
}

var (
	gcpRole             = regexp.MustCompile(`^(roles|projects/[a-z0-9-]+/roles|organizations/[0-9]+/roles)/[\w.]+$`)
	gcpProject          = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	gcpNumber           = regexp.MustCompile(`^[0-9]+$`)
	serviceAccountEmail = regexp.MustCompile(`^[a-z0-9-]+@[a-z0-9.-]+\.gserviceaccount\.com$`)

	// Google accepts no condition on these, so nothing would end them.
	unconditional = []string{"roles/owner", "roles/editor", "roles/viewer"}
	// Whoever holds one of these can give themselves any other for good.
	selfRaising = []string{
		"roles/admin", "roles/iam.securityAdmin", "roles/resourcemanager.projectIamAdmin",
		"roles/resourcemanager.folderAdmin", "roles/resourcemanager.folderIamAdmin", "roles/resourcemanager.organizationAdmin",
	}
)

func (g *GCP) validate() error {
	if g.ServiceAccount != nil {
		if len(g.Roles) > 0 || count(g.Project != "", g.Folder != "", g.Organization != "") > 0 {
			return errors.New("serviceAccount goes without roles, project, folder and organization: what it can do is up to its own IAM roles")
		}
		errs := []error{listed("serviceAccount.scopes", g.ServiceAccount.Scopes, isHTTPS, "an https address, such as https://www.googleapis.com/auth/cloud-platform")}
		if !serviceAccountEmail.MatchString(g.ServiceAccount.Email) {
			errs = append(errs, fmt.Errorf("serviceAccount.email %q is not that of a service account", g.ServiceAccount.Email))
		}
		return errors.Join(errs...)
	}
	var errs []error
	if count(g.Project != "", g.Folder != "", g.Organization != "") != 1 {
		errs = append(errs, errors.New("set exactly one of project, folder or organization, or a serviceAccount"))
	}
	if g.Project != "" && !gcpProject.MatchString(g.Project) {
		errs = append(errs, fmt.Errorf("project %q is not a project ID", g.Project))
	}
	for name, number := range map[string]string{"folder": g.Folder, "organization": g.Organization} {
		if number != "" && !gcpNumber.MatchString(number) {
			errs = append(errs, fmt.Errorf("%s %q is not its number", name, number))
		}
	}
	errs = append(errs, listed("roles", g.Roles, gcpRole.MatchString, "an IAM role, such as roles/container.admin"))
	for _, role := range g.Roles {
		if slices.Contains(unconditional, role) {
			errs = append(errs, fmt.Errorf("roles: Google cannot limit %s in time; name predefined or custom roles", role))
		}
		if slices.Contains(selfRaising, role) {
			errs = append(errs, fmt.Errorf("roles: %s can change who has access, so whoever gets it could keep it", role))
		}
	}
	return errors.Join(errs...)
}

func (g *GCP) access() []Access {
	if g.ServiceAccount != nil {
		return anyAccess
	}
	return nil
}

func (g *GCP) powerful() string {
	for _, role := range g.Roles {
		if strings.Contains(strings.ToLower(role), "admin") {
			return role + " administers what it is for"
		}
	}
	return ""
}

// Kubernetes is a cluster that accepts telltale's tokens, whose groups its RBAC
// binds to a role.
type Kubernetes struct {
	Cluster     string   `json:"cluster" clicky:"required,title=Cluster,desc=Name of the cluster in the broker"`
	ClusterRole string   `json:"clusterRole,omitempty" clicky:"title=Cluster role"`
	Role        string   `json:"role,omitempty" clicky:"title=Role,desc=A role in each of the namespaces"`
	Namespaces  []string `json:"namespaces,omitempty" clicky:"title=Namespaces,desc=The only namespaces it covers; required with role"`
}

var namespaceName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func (k *Kubernetes) validate() error {
	errs := []error{blank("cluster", k.Cluster)}
	if count(k.ClusterRole != "", k.Role != "") != 1 {
		errs = append(errs, errors.New("set exactly one of clusterRole or role"))
	}
	if k.Role != "" || len(k.Namespaces) > 0 {
		errs = append(errs, listed("namespaces", k.Namespaces, namespaceName.MatchString, "a namespace"))
	}
	return errors.Join(errs...)
}

// Clusters are on private networks, which a gateway on the internet cannot
// reach.
func (k *Kubernetes) access() []Access { return slices.Concat([]Access{LocalProxy}, installs) }

func (k *Kubernetes) powerful() string {
	if k.ClusterRole == "cluster-admin" {
		return "cluster-admin can do everything"
	}
	return ""
}

// AI are the models of an AI service.
type AI struct {
	Credential string   `json:"credential" clicky:"required,title=Credential,desc=Name of the API key in the gateway"`
	Models     []string `json:"models" clicky:"required,title=Models,desc=Models by name or glob such as claude-*"`
}

func (a *AI) validate() error {
	return errors.Join(blank("credential", a.Credential), listed("models", a.Models, glob, "the name of a model or a glob"))
}

func (a *AI) access() []Access { return remoteOnly }

func (a *AI) powerful() string { return "" }

// Cloudflare is one account of Cloudflare's, with its own names of permissions.
type Cloudflare struct {
	Credential  string   `json:"credential" clicky:"required,title=Credential,desc=Name of the API token in the gateway"`
	Account     string   `json:"account" clicky:"required,title=Account,desc=ID of the account"`
	Permissions []string `json:"permissions" clicky:"required,title=Permissions,desc=Cloudflare's permissions such as d1:write"`
}

var (
	cloudflareAccount    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	cloudflarePermission = regexp.MustCompile(`^[a-z0-9-]+(:[a-z0-9-]+)+$`)
)

func (c *Cloudflare) validate() error {
	errs := []error{blank("credential", c.Credential), listed("permissions", c.Permissions, cloudflarePermission.MatchString, "a permission, such as d1:write")}
	if !cloudflareAccount.MatchString(c.Account) {
		errs = append(errs, fmt.Errorf("account %q is not the ID of an account", c.Account))
	}
	return errors.Join(errs...)
}

func (c *Cloudflare) access() []Access { return remoteOnly }

func (c *Cloudflare) powerful() string { return "" }

// MCP are tools of an MCP server.
type MCP struct {
	URL        string   `json:"url" clicky:"required,title=URL,desc=The server's https address on the public internet"`
	Credential string   `json:"credential,omitempty" clicky:"title=Credential,desc=Name of the gateway's credential for this server; empty when it needs none"`
	Tools      []string `json:"tools" clicky:"required,title=Tools,desc=Tools by name; * is all and those added later"`
}

func (m *MCP) validate() error {
	errs := []error{listed("tools", m.Tools, func(tool string) bool { return strings.TrimSpace(tool) != "" }, "the name of a tool")}
	if err := policy.PublicAddress(m.URL); err != nil {
		errs = append(errs, fmt.Errorf("url: %w", err))
	}
	return errors.Join(errs...)
}

func (m *MCP) access() []Access { return remoteOnly }

func (m *MCP) powerful() string { return "" }

// HTTP is any other API that takes its credential in a header.
type HTTP struct {
	Credential string   `json:"credential" clicky:"required,title=Credential,desc=Name of the credential in the gateway"`
	URL        string   `json:"url" clicky:"required,title=URL,desc=The API's https address on the public internet"`
	Methods    []string `json:"methods" clicky:"required,title=Methods,desc=HTTP methods such as GET"`
	Paths      []string `json:"paths" clicky:"required,title=Paths,desc=Paths under the address; * is within one part and ** any number of them"`
}

var httpMethods = []string{"GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH", "DELETE"}

func (h *HTTP) validate() error {
	errs := []error{
		blank("credential", h.Credential),
		listed("methods", h.Methods, func(method string) bool { return slices.Contains(httpMethods, method) }, "one of "+strings.Join(httpMethods, ", ")),
		listed("paths", h.Paths, func(at string) bool { return strings.HasPrefix(at, "/") && glob(at) }, "a path that starts with /"),
	}
	if err := policy.PublicAddress(h.URL); err != nil {
		errs = append(errs, fmt.Errorf("url: %w", err))
	}
	return errors.Join(errs...)
}

func (h *HTTP) access() []Access { return remoteOnly }

func (h *HTTP) powerful() string { return "" }
