// Package gcp gives IAM roles of Google Cloud to the person's own account, with a
// condition that ends them, or opens a service account.
package gcp

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/flanksource/telltale/pkg/access/credential"
)

// Type is its name in Cedar actions and credentials.
const Type = "gcp"

type Role struct {
	Project        string          `json:"project,omitempty" clicky:"title=Project,desc=ID of the project"`
	Folder         string          `json:"folder,omitempty" clicky:"title=Folder,desc=Number of the folder"`
	Organization   string          `json:"organization,omitempty" clicky:"title=Organization,desc=Number of the organization"`
	Roles          []string        `json:"roles,omitempty" clicky:"title=Roles,desc=Predefined or custom IAM roles for the person's own account"`
	ServiceAccount *ServiceAccount `json:"serviceAccount,omitempty" clicky:"title=Service account,desc=Short-lived tokens of a service account"`
}

type ServiceAccount struct {
	Email  string   `json:"email" clicky:"required,title=Email,desc=Email of the service account that the tokens are for"`
	Scopes []string `json:"scopes" clicky:"required,title=Scopes,desc=OAuth scopes of its tokens"`
}

var (
	roleName            = regexp.MustCompile(`^(roles|projects/[a-z0-9-]+/roles|organizations/[0-9]+/roles)/[\w.]+$`)
	projectID           = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	number              = regexp.MustCompile(`^[0-9]+$`)
	serviceAccountEmail = regexp.MustCompile(`^[a-z0-9-]+@[a-z0-9.-]+\.gserviceaccount\.com$`)

	// Google accepts no condition on these, so nothing would end them.
	unconditional = []string{"roles/owner", "roles/editor", "roles/viewer"}
	// Whoever holds one of these can give themselves any other for good.
	selfRaising = []string{
		"roles/admin", "roles/iam.securityAdmin", "roles/resourcemanager.projectIamAdmin",
		"roles/resourcemanager.folderAdmin", "roles/resourcemanager.folderIamAdmin", "roles/resourcemanager.organizationAdmin",
	}
)

func (r *Role) Validate() error {
	if r.ServiceAccount != nil {
		if len(r.Roles) > 0 || credential.Count(r.Project != "", r.Folder != "", r.Organization != "") > 0 {
			return errors.New("serviceAccount goes without roles, project, folder and organization: what it can do is up to its own IAM roles")
		}
		errs := []error{credential.List{Field: "serviceAccount.scopes", Values: r.ServiceAccount.Scopes, Valid: credential.HTTPS, Want: "an https address, such as https://www.googleapis.com/auth/cloud-platform"}.Check()}
		if !serviceAccountEmail.MatchString(r.ServiceAccount.Email) {
			errs = append(errs, fmt.Errorf("serviceAccount.email %q is not that of a service account", r.ServiceAccount.Email))
		}
		return errors.Join(errs...)
	}
	var errs []error
	if credential.Count(r.Project != "", r.Folder != "", r.Organization != "") != 1 {
		errs = append(errs, errors.New("set exactly one of project, folder or organization, or a serviceAccount"))
	}
	if r.Project != "" && !projectID.MatchString(r.Project) {
		errs = append(errs, fmt.Errorf("project %q is not a project ID", r.Project))
	}
	for name, value := range map[string]string{"folder": r.Folder, "organization": r.Organization} {
		if value != "" && !number.MatchString(value) {
			errs = append(errs, fmt.Errorf("%s %q is not its number", name, value))
		}
	}
	errs = append(errs, credential.List{Field: "roles", Values: r.Roles, Valid: roleName.MatchString, Want: "an IAM role, such as roles/container.admin"}.Check())
	for _, role := range r.Roles {
		if slices.Contains(unconditional, role) {
			errs = append(errs, fmt.Errorf("roles: Google cannot limit %s in time; name predefined or custom roles", role))
		}
		if slices.Contains(selfRaising, role) {
			errs = append(errs, fmt.Errorf("roles: %s can change who has access, so whoever gets it could keep it", role))
		}
	}
	return errors.Join(errs...)
}

func (r *Role) Supports() credential.Support {
	var support credential.Support
	if r.ServiceAccount != nil {
		support.Access = credential.Anywhere()
	}
	for _, role := range r.Roles {
		if strings.Contains(strings.ToLower(role), "admin") {
			support.Privileged = role + " administers what it is for"
			break
		}
	}
	return support
}
