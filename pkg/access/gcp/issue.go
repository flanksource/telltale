package gcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/issuer"
)

var workloadProvider = regexp.MustCompile(`^projects/[0-9]+/locations/global/workloadIdentityPools/[a-z0-9-]+/providers/[a-z0-9-]+$`)

// Federation acts as service accounts without a key of theirs: Google trusts what
// Assertion signs, through workload identity federation.
type Federation struct {
	// Provider is the workload identity provider that trusts the signature, as
	// projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>.
	Provider string
	// Transport must keep nothing.
	Transport http.RoundTripper
}

// Validate is the static check of the options: it reads nothing.
func (f Federation) Validate() error {
	if !workloadProvider.MatchString(f.Provider) {
		return fmt.Errorf("google needs a provider such as projects/123/locations/global/workloadIdentityPools/<pool>/providers/<provider>, not %q", f.Provider)
	}
	if f.Transport == nil {
		return errors.New("there is no way to reach Google")
	}
	return nil
}

// Audience is what an assertion for the provider is for.
func (f Federation) Audience() string { return "https://iam.googleapis.com/" + f.Provider }

// Wanted is a token of a service account.
type Wanted struct {
	Account  string
	Scopes   []string
	Lifetime time.Duration
	// Assertion is signed for Audience.
	Assertion string
}

// Token swaps the assertion for a token of the provider, and that for one of the
// account.
func (f Federation) Token(ctx context.Context, want Wanted) (string, error) {
	if !serviceAccountEmail.MatchString(want.Account) {
		return "", fmt.Errorf("%q is not the email of a service account", want.Account)
	}
	var federated struct {
		Token string `json:"access_token"`
	}
	if err := credential.Ask(ctx, f.Transport, credential.Call{Method: http.MethodPost, URL: "https://sts.googleapis.com/v1/token", Secrets: []string{want.Assertion}, JSON: map[string]string{
		"grantType": "urn:ietf:params:oauth:grant-type:token-exchange", "requestedTokenType": "urn:ietf:params:oauth:token-type:access_token",
		"subjectTokenType": "urn:ietf:params:oauth:token-type:jwt", "subjectToken": want.Assertion,
		"audience": "//iam.googleapis.com/" + f.Provider, "scope": "https://www.googleapis.com/auth/iam",
	}}, &federated); err != nil {
		return "", fmt.Errorf("google did not take the signature: %w", err)
	}
	var given struct {
		Token string `json:"accessToken"`
	}
	if err := credential.Ask(ctx, f.Transport, credential.Call{
		Method: http.MethodPost, URL: "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" + want.Account + ":generateAccessToken", Bearer: federated.Token,
		JSON: map[string]any{"scope": want.Scopes, "lifetime": strconv.FormatInt(int64(want.Lifetime/time.Second), 10) + "s"},
	}, &given); err != nil {
		return "", fmt.Errorf("act as %s: %w", want.Account, err)
	}
	if given.Token == "" {
		return "", errors.New("the answer of Google lacks a token")
	}
	return given.Token, nil
}

// Issuer makes tokens of service accounts that let the broker act as them.
type Issuer struct {
	Signer *issuer.Issuer
	Federation
}

type token struct {
	Token string `json:"token"`
}

// Check refuses every role where the broker has no provider.
func (i Issuer) Check(credential.Role) error { return i.Validate() }

// Issue asks for a token that ends with the lease.
func (i Issuer) Issue(ctx context.Context, lease credential.Lease) (*credential.Issued, error) {
	account := lease.Role.(*Role).ServiceAccount
	if account == nil {
		return nil, errors.New("gcp: only a service account has tokens to give")
	}
	subject, err := issuer.Subject(lease.Name, lease.Caller)
	if err != nil {
		return nil, err
	}
	signed, err := i.Signer.Sign(issuer.Token{Subject: subject, Audience: i.Audience(), Until: lease.Until})
	if err != nil {
		return nil, err
	}
	given, err := i.Token(ctx, Wanted{Account: account.Email, Scopes: account.Scopes, Lifetime: lease.Until.Sub(i.Signer.Now()), Assertion: signed})
	if err != nil {
		return nil, err
	}
	return credential.New(lease, Type, token{given})
}

// others are other ways that Google's tools and Terraform find to sign in.
var others = []string{
	"CLOUDSDK_AUTH_ACCESS_TOKEN_FILE", "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE", "CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT",
	"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_CREDENTIALS", "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT",
}

// Installer gives one token to gcloud and to Terraform. Tools that read
// application default credentials alone do not see it.
type Installer struct{}

func (Installer) Usage() credential.Usage {
	return credential.Usage{Gives: "CLOUDSDK_AUTH_ACCESS_TOKEN and GOOGLE_OAUTH_ACCESS_TOKEN", Several: "One at a time"}
}

func (Installer) Install(issued []credential.Issued, _ credential.Options) (*credential.Installation, error) {
	if err := credential.Single(issued, "gcloud and Terraform"); err != nil {
		return nil, err
	}
	made, err := credential.Read[token](issued[0])
	if err != nil {
		return nil, err
	}
	return &credential.Installation{Unset: others, Set: map[string]string{"CLOUDSDK_AUTH_ACCESS_TOKEN": made.Token, "GOOGLE_OAUTH_ACCESS_TOKEN": made.Token}}, nil
}
