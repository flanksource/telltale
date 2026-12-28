package accessserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/github"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

// apps make tokens of the GitHub Apps whose keys a VaultPolicy has. A role names the
// secret as its credential. The VaultPolicy limits what any role can have of it.
type apps struct {
	policies  *policies
	sign      github.Sign
	mounted   github.Sign
	transport http.RoundTripper
}

func (a *apps) Check(role credential.Role) error {
	_, _, err := a.covering(role)
	return err
}

func (a *apps) Issue(ctx context.Context, lease credential.Lease) (*credential.Issued, error) {
	vault, installed, err := a.covering(lease.Role)
	if err != nil {
		return nil, err
	}
	app := lease.Role.(*github.Role).App
	for _, repository := range app.Repositories {
		if _, err := vault.Spec.Operations[0].Authorize(lease.Caller, app.Credential, map[string]any{"repository": repository}); err != nil {
			return nil, fmt.Errorf("VaultPolicy %s, repository %s: %w", vault.Name, repository, err)
		}
	}
	sign := a.sign
	if vaultpolicy.IsMountedKey(installed.Key) {
		sign = a.mounted
	}
	issuer := github.Issuer{Apps: map[string]github.Installed{app.Credential: installed}, Sign: sign, Transport: a.transport, Now: time.Now}
	return issuer.Issue(ctx, lease)
}

// levels are those of a permission, from the least.
var levels = []string{"read", "write", "admin"}

// covering is the policy that allows a role its permissions, and the App.
func (a *apps) covering(role credential.Role) (*vaultpolicy.VaultPolicy, github.Installed, error) {
	var none github.Installed
	app := role.(*github.Role).App
	if app == nil {
		return nil, none, errors.New("github: only an App has tokens to give")
	}
	vault := a.policies.vault(app.Credential)
	if vault == nil {
		return nil, none, fmt.Errorf("no VaultPolicy in use has the secret %q of the GitHub App", app.Credential)
	}
	limits := vault.Spec.Operations[0].GitHub
	for name, level := range app.Permissions {
		if slices.Index(levels, level) > slices.Index(levels, limits.Permissions[name]) {
			return nil, none, fmt.Errorf("VaultPolicy %s does not allow the permission %s: %s", vault.Name, name, level)
		}
	}
	installation, err := strconv.ParseInt(limits.InstallationID, 10, 64)
	if err != nil || installation < 1 {
		return nil, none, fmt.Errorf("VaultPolicy %s: installationId %q is not a number", vault.Name, limits.InstallationID)
	}
	key, _ := vault.KeyOf(app.Credential)
	return vault, github.Installed{ClientID: limits.AppID, InstallationID: installation, Key: key}, nil
}
