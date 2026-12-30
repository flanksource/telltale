package accessserver

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/github"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

// apps make tokens of the GitHub Apps whose keys a VaultPolicy has. A role names the
// secret as its credential. The VaultPolicy limits what any role can have of it.
type apps struct {
	policies  *policies
	sign      github.Sign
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
	key, found := vault.SigningKey(app.Credential)
	if !found {
		return nil, errors.New("GitHub App has no signing key")
	}
	sign := a.sign
	installed.Key = key.KMS
	if key.ValueFrom != nil {
		ref := key.ValueFrom.SecretKeyRef
		installed.Key = ref.Name
		sign = github.Secrets(func(name string) (string, error) {
			secrets := a.policies.resources.Resource(schema.GroupVersionResource{Version: "v1", Resource: "secrets"})
			object, err := secrets.Namespace(a.policies.namespace).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return "", errors.New("cannot read the GitHub App Secret")
			}
			data, ok, err := unstructured.NestedString(object.Object, "data", ref.Key)
			if err != nil || !ok || data == "" {
				return "", errors.New("the GitHub App Secret lacks the selected data key")
			}
			pem, err := base64.StdEncoding.DecodeString(data)
			if err != nil {
				return "", errors.New("invalid GitHub App Secret data")
			}
			return string(pem), nil
		})
	} else if sign == nil {
		return nil, errors.New("no KMS signer configured")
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
	return vault, github.Installed{ClientID: limits.AppID, InstallationID: installation}, nil
}
