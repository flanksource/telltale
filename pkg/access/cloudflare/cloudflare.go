// Package cloudflare opens one account of Cloudflare's through a gateway that
// holds the API token.
package cloudflare

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/flanksource/telltale/pkg/access/credential"
)

// Type is its name in Cedar actions and credentials.
const Type = "cloudflare"

const address = "https://api.cloudflare.com"

// Role is one account, with Cloudflare's own names of permissions.
type Role struct {
	Credential  string   `json:"credential" clicky:"required,title=Credential,desc=Name of the API token in the gateway"`
	Account     string   `json:"account" clicky:"required,title=Account,desc=ID of the account"`
	Permissions []string `json:"permissions" clicky:"required,title=Permissions,desc=Cloudflare's permissions such as d1:write"`
}

var (
	accountID  = regexp.MustCompile(`^[0-9a-f]{32}$`)
	permission = regexp.MustCompile(`^[a-z0-9-]+(:[a-z0-9-]+)+$`)
)

func (r *Role) Validate() error {
	errs := []error{credential.Blank("credential", r.Credential),
		credential.List{Field: "permissions", Values: r.Permissions, Valid: permission.MatchString, Want: "a permission, such as d1:write"}.Check()}
	if !accountID.MatchString(r.Account) {
		errs = append(errs, fmt.Errorf("account %q is not the ID of an account", r.Account))
	}
	return errors.Join(errs...)
}

func (r *Role) Supports() credential.Support {
	return credential.Support{Access: credential.GatewayOnly()}
}

func (r *Role) Upstream() credential.Upstream {
	upstream := credential.Upstream{Engine: credential.Cloudflare, Address: address, Credential: r.Credential, Account: r.Account}
	for _, permission := range r.Permissions {
		upstream.Actions = append(upstream.Actions, Type+":"+permission)
	}
	return upstream
}
