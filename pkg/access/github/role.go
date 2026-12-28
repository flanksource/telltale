// Package github opens repositories with the tokens of a GitHub App, or raises
// the person's own account for as long as the grant lasts.
package github

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/flanksource/telltale/pkg/access/credential"
)

// Type is its name in Cedar actions and credentials.
const Type = "github"

type Role struct {
	App     *App     `json:"app,omitempty" clicky:"title=App,desc=Short-lived tokens of a GitHub App"`
	Team    *Team    `json:"team,omitempty" clicky:"title=Team,desc=Membership of a team"`
	OrgRole *OrgRole `json:"orgRole,omitempty" clicky:"title=Organization role,desc=A role in the organization"`
}

type App struct {
	Credential   string            `json:"credential" clicky:"required,title=Credential,desc=Name of the App's credential in the broker"`
	Repositories []string          `json:"repositories" clicky:"required,title=Repositories,desc=Repository names without the owner"`
	Permissions  map[string]string `json:"permissions" clicky:"required,title=Permissions,desc=GitHub App permissions such as contents: read"`
}

type Team struct {
	Org  string `json:"org" clicky:"required,title=Organization,desc=Organization that the team is in"`
	Team string `json:"team" clicky:"required,title=Team,desc=Slug of the team"`
}

type OrgRole struct {
	Org  string `json:"org" clicky:"required,title=Organization,desc=Organization that the role is in"`
	Role string `json:"role" clicky:"required,title=Role,desc=admin makes the person an owner"`
}

var (
	repositoryName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	permissionName = regexp.MustCompile(`^[a-z][a-z_]*$`)
)

func (r *Role) Validate() error {
	if credential.Count(r.App != nil, r.Team != nil, r.OrgRole != nil) != 1 {
		return errors.New("set exactly one of app, team or orgRole")
	}
	switch {
	case r.Team != nil:
		return credential.Blank("team.org", r.Team.Org, "team.team", r.Team.Team)
	case r.OrgRole != nil:
		return errors.Join(credential.Blank("orgRole.org", r.OrgRole.Org), credential.Known("orgRole.role", r.OrgRole.Role, "admin"))
	}
	errs := []error{credential.Blank("app.credential", r.App.Credential),
		credential.List{Field: "app.repositories", Values: r.App.Repositories, Valid: repositoryName.MatchString, Want: "a repository name without its owner"}.Check()}
	if len(r.App.Permissions) == 0 {
		errs = append(errs, errors.New("app.permissions is required: name each, since leaving it out must not mean all"))
	}
	for name, level := range r.App.Permissions {
		if !permissionName.MatchString(name) {
			errs = append(errs, fmt.Errorf("app.permissions: %q is not a permission, such as pull_requests", name))
		}
		errs = append(errs, credential.Known("app.permissions."+name, level, "read", "write", "admin"))
	}
	return errors.Join(errs...)
}

func (r *Role) Supports() credential.Support {
	if r.OrgRole != nil {
		return credential.Support{Privileged: "it makes somebody an owner of the organization"}
	}
	if r.App == nil {
		return credential.Support{}
	}
	support := credential.Support{Access: credential.Anywhere(), Lifetime: lifetime}
	if r.App.Permissions["administration"] == "write" {
		support.Privileged = "it can administer repositories"
	}
	return support
}
