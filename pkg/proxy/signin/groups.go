package signin

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// GoogleGroups reads the groups of people in Google Workspace as a service
// account whose only role is Groups Reader. It holds no key of the account:
// Google trusts what Assertion signs, through workload identity federation.
type GoogleGroups struct {
	// Account is the service account's email.
	Account string
	// Provider is the workload identity provider that trusts the signature, as
	// projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>.
	Provider string
	// Assertion signs a token for an audience, in the name of this server.
	Assertion func(ctx context.Context, audience string) (string, error)
	// Transport must keep nothing.
	Transport http.RoundTripper
}

const (
	groupsScope = "https://www.googleapis.com/auth/cloud-identity.groups.readonly"
	// maxGroupPages of 1000 groups are more than anybody is in.
	maxGroupPages = 5
)

var (
	serviceAccount   = regexp.MustCompile(`^[a-z0-9-]+@[a-z0-9.-]+\.gserviceaccount\.com$`)
	workloadProvider = regexp.MustCompile(`^projects/[0-9]+/locations/global/workloadIdentityPools/[a-z0-9-]+/providers/[a-z0-9-]+$`)
	// quotable is an email that means nothing more inside a quoted CEL string.
	quotable = regexp.MustCompile(`^[^\s'"\\]+@[^\s'"\\]+$`)
)

// Validate is the static check of the options: it reads nothing.
func (g GoogleGroups) Validate() error {
	if !serviceAccount.MatchString(g.Account) {
		return fmt.Errorf("groups need the email of a service account, not %q", g.Account)
	}
	if !workloadProvider.MatchString(g.Provider) {
		return fmt.Errorf("groups need a provider such as projects/123/locations/global/workloadIdentityPools/<pool>/providers/<provider>, not %q", g.Provider)
	}
	if g.Assertion == nil || g.Transport == nil {
		return errors.New("groups need a signature and a way to reach Google")
	}
	return nil
}

// Of are the emails of the groups that a person is in directly. A group inside
// another does not count: Google answers that for its larger editions alone.
func (g GoogleGroups) Of(ctx context.Context, caller *identity.Caller) ([]string, error) {
	email, _ := caller.Claims["email"].(string)
	if verified, _ := caller.Claims["email_verified"].(bool); !verified || !quotable.MatchString(email) {
		return nil, errors.New("groups: the person has no verified email that can be looked up")
	}
	token, err := g.token(ctx)
	if err != nil {
		return nil, err
	}
	query := url.Values{"pageSize": {"1000"}, "query": {"member_key_id == '" + email + "' && 'cloudidentity.googleapis.com/groups.discussion_forum' in labels"}}
	var names []string
	for range maxGroupPages {
		var page struct {
			Memberships []struct {
				GroupKey struct {
					ID string `json:"id"`
				} `json:"groupKey"`
			} `json:"memberships"`
			Next string `json:"nextPageToken"`
		}
		if err := g.ask(ctx, "https://cloudidentity.googleapis.com/v1/groups/-/memberships:searchDirectGroups?"+query.Encode(), token, nil, &page); err != nil {
			return nil, fmt.Errorf("the groups of a person: %w", err)
		}
		for _, membership := range page.Memberships {
			names = append(names, membership.GroupKey.ID)
		}
		if page.Next == "" {
			return names, nil
		}
		query.Set("pageToken", page.Next)
	}
	return nil, fmt.Errorf("groups: the person is in more than %d pages of them", maxGroupPages)
}

// token is one of the service account that can read groups for five minutes.
func (g GoogleGroups) token(ctx context.Context) (string, error) {
	assertion, err := g.Assertion(ctx, "https://iam.googleapis.com/"+g.Provider)
	if err != nil {
		return "", fmt.Errorf("sign for Google: %w", err)
	}
	var federated struct {
		Token string `json:"access_token"`
	}
	if err := g.ask(ctx, "https://sts.googleapis.com/v1/token", "", map[string]string{
		"grantType": "urn:ietf:params:oauth:grant-type:token-exchange", "requestedTokenType": "urn:ietf:params:oauth:token-type:access_token",
		"subjectTokenType": "urn:ietf:params:oauth:token-type:jwt", "subjectToken": assertion,
		"audience": "//iam.googleapis.com/" + g.Provider, "scope": "https://www.googleapis.com/auth/iam",
	}, &federated); err != nil {
		return "", fmt.Errorf("google did not take the signature: %w", err)
	}
	var given struct {
		Token string `json:"accessToken"`
	}
	if err := g.ask(ctx, "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/"+g.Account+":generateAccessToken", federated.Token,
		map[string]any{"scope": []string{groupsScope}, "lifetime": "300s"}, &given); err != nil {
		return "", fmt.Errorf("act as %s: %w", g.Account, err)
	}
	return given.Token, nil
}

// ask posts body, or gets without one.
func (g GoogleGroups) ask(ctx context.Context, address, token string, body, into any) error {
	method, sent := http.MethodGet, []byte(nil)
	if body != nil {
		var err error
		if sent, err = json.Marshal(body); err != nil {
			return err
		}
		method = http.MethodPost
	}
	r, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(sent))
	if err != nil {
		return err
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return read(g.Transport, r, into)
}

// group sets the groups that a person is in now. What a provider's token says
// of them, or what they were at sign-in, does not count.
func (s *Server) group(ctx context.Context, caller *identity.Caller) error {
	if s.Groups == nil {
		return nil
	}
	names, err := s.Groups(ctx, caller)
	if err != nil {
		return err
	}
	groups := make([]any, len(names))
	for i, name := range names {
		groups[i] = strings.ToLower(name)
	}
	caller.Claims[groupsClaim] = groups
	return nil
}

const groupsClaim = "groups"
