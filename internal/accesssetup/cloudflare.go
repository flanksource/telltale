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
	// Zone is the only one that the token is for. Without it, it is for the account.
	Zone          string
	Name          string
	Permissions   []string
	Store, Secret string
	Expires       time.Time
}

// Plan is what Create does.
func (t Token) Plan() []string {
	where := "the account " + t.Account
	if t.Zone != "" {
		where = "the zone " + t.Zone + " alone"
	}
	return []string{
		fmt.Sprintf("Make the token %q with %s for %s, until %s", t.Name, strings.Join(t.Permissions, ", "), where, t.Expires.Format(time.DateOnly)),
		fmt.Sprintf("Try the token, and put it into the Secrets Store %s as %s", t.Store, t.Secret),
	}
}

// Create uses a setup token, which may make tokens and write secrets. It leaves no
// new token behind that it could not store.
func (c Cloudflare) Create(ctx context.Context, setup string, token Token) error {
	client, err := c.client(token.Account, setup)
	if err != nil {
		return err
	}
	grant := cloudflare.Grant{Resource: cloudflare.OnAccount(token.Account)}
	if token.Zone != "" {
		grant.Resource = cloudflare.OnZone(token.Zone)
	}
	if grant.Permissions, err = permissions(ctx, client, token.Permissions); err != nil {
		return err
	}
	// Whether secrets can be written is known only later, and whether they can be seen now.
	if _, err := client.FindSecret(ctx, token.Store, token.Secret); err != nil {
		return fmt.Errorf("look into the Secrets Store %s: %w", token.Store, err)
	}
	made, err := client.CreateToken(ctx, cloudflare.TokenRequest{Name: token.Name, Expires: token.Expires, Grants: []cloudflare.Grant{grant}})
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

// permissions are the IDs of permissions by their names.
func permissions(ctx context.Context, client *cloudflare.Client, names []string) ([]string, error) {
	all, err := client.ListPermissions(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the permissions of the account: %w", err)
	}
	ids := make([]string, len(names))
	for i, name := range names {
		found := slices.DeleteFunc(slices.Clone(all), func(one cloudflare.Permission) bool { return one.Name != name })
		if len(found) != 1 {
			return nil, fmt.Errorf("the account has %d permissions named %q, not 1", len(found), name)
		}
		ids[i] = found[0].ID
	}
	return ids, nil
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
