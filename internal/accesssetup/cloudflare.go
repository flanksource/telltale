package accesssetup

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/flanksource/commons-db/cloud/cloudflare"
)

// Cloudflare makes API tokens of an account, and puts them straight into Secrets Store.
type Cloudflare struct {
	// Endpoint is empty but for tests.
	Endpoint string
	Poll     time.Duration
}

// Token is what to make, and where it goes.
type Token struct {
	Account string
	// Zone is the only one that permissions of zones are for. Those of accounts are for
	// the account.
	Zone          string
	Name          string
	Permissions   []Permission
	Store, Secret string
	Expires       time.Time
}

// Plan is what Create does.
func (t Token) Plan() []string {
	names := make([]string, len(t.Permissions))
	for i, permission := range t.Permissions {
		names[i] = permission.Name
	}
	where := "the account " + t.Account
	if t.Zone != "" {
		where += ", and of its zones only for " + t.Zone
	}
	return []string{
		fmt.Sprintf("Make the token %q with %s for %s, until %s", t.Name, strings.Join(names, ", "), where, t.Expires.Format(time.DateOnly)),
		fmt.Sprintf("Try the token, and put it into the Secrets Store %s as %s", t.Store, t.Secret),
	}
}

// Scopes are what a login needs for Create. Cloudflare gives a new token no more than
// the login has, so those of its permissions are among them.
func (t Token) Scopes() []string {
	scopes := []string{"account-api-tokens.write", "secrets-store.write"}
	for _, permission := range t.Permissions {
		scopes = append(scopes, permission.Scope)
	}
	slices.Sort(scopes)
	return slices.Compact(scopes)
}

// Create uses a login or a token, which may make tokens and write secrets. It leaves no
// new token behind that it could not store.
func (c Cloudflare) Create(ctx context.Context, setup string, token Token) error {
	client, err := c.client(token.Account, setup)
	if err != nil {
		return err
	}
	grants, err := token.grants(ctx, client)
	if err != nil {
		return err
	}
	// Whether secrets can be written is known only later, and whether they can be seen now.
	if _, err := client.FindSecret(ctx, token.Store, token.Secret); err != nil {
		return fmt.Errorf("look into the Secrets Store %s: %w", token.Store, err)
	}
	made, err := client.CreateToken(ctx, cloudflare.TokenRequest{Name: token.Name, Expires: token.Expires, Grants: grants})
	if err != nil {
		return fmt.Errorf("make the token %q: %w", token.Name, err)
	}
	if err = c.try(ctx, token.Account, made.Value); err == nil {
		err = client.PutSecret(ctx, token.Store, token.Secret, made.Value)
	}
	if err == nil {
		return nil
	}
	// Also when this is stopped.
	after, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer stop()
	if problem := client.DeleteToken(after, made.ID); problem != nil {
		return errors.Join(err, fmt.Errorf("the token %q was not stored and is still there; delete it in Cloudflare: %w", token.Name, problem))
	}
	return fmt.Errorf("the new token was not stored, and is deleted again: %w", err)
}

func (c Cloudflare) client(account, token string) (*cloudflare.Client, error) {
	return cloudflare.New(cloudflare.Options{AccountID: account, Endpoint: c.Endpoint, Token: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})})
}

// grants are the permissions, each on the kind of resource that it is for.
func (t Token) grants(ctx context.Context, client *cloudflare.Client) ([]cloudflare.Grant, error) {
	all, err := client.ListPermissions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the permissions of the account: %w", err)
	}
	var account, zone []string
	for _, wanted := range t.Permissions {
		found := slices.DeleteFunc(slices.Clone(all), func(one cloudflare.Permission) bool { return one.Name != wanted.Name })
		if len(found) != 1 {
			return nil, fmt.Errorf("the account has %d permissions named %q, not 1", len(found), wanted.Name)
		}
		switch one := found[0]; {
		case slices.Contains(one.Scopes, "com.cloudflare.api.account"):
			account = append(account, one.ID)
		case !slices.Contains(one.Scopes, "com.cloudflare.api.account.zone"):
			return nil, fmt.Errorf("the permission %q is for neither accounts nor zones, but for %s", one.Name, strings.Join(one.Scopes, ", "))
		case t.Zone == "":
			return nil, fmt.Errorf("the permission %q is for a zone: say which with --zone", one.Name)
		default:
			zone = append(zone, one.ID)
		}
	}
	var grants []cloudflare.Grant
	if len(account) > 0 {
		grants = append(grants, cloudflare.Grant{Resource: cloudflare.OnAccount(t.Account), Permissions: account})
	}
	if len(zone) > 0 {
		grants = append(grants, cloudflare.Grant{Resource: cloudflare.OnZone(t.Zone), Permissions: zone})
	}
	return grants, nil
}

// try waits until the token works: a new one takes some seconds.
func (c Cloudflare) try(ctx context.Context, account, value string) error {
	client, err := c.client(account, value)
	if err != nil {
		return err
	}
	for attempt := 1; ; attempt++ {
		token, err := client.VerifyToken(ctx)
		if err == nil && token.Status == "active" {
			return nil
		}
		if err == nil {
			err = fmt.Errorf("its status is %q", token.Status)
		}
		if attempt == 9 {
			return fmt.Errorf("the new token does not work: %w", err)
		}
		if err := wait(ctx, c.Poll); err != nil {
			return err
		}
	}
}
