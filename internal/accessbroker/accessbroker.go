// Package accessbroker puts the access broker together from the settings of where
// it runs, which is a Cloudflare Worker or `telltale access serve`: the sign-in of
// people, and pkg/access/broker over HTTP.
//
// It has no passkeys yet, so a role that needs a second factor or an approver is
// never granted.
package accessbroker

import (
	"context"
	"crypto/rsa"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/flanksource/telltale/internal/callers"
	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/aws"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/gcp"
	"github.com/flanksource/telltale/pkg/access/github"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/access/kubernetes"
	"github.com/flanksource/telltale/pkg/access/oidc"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/oauth"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	"github.com/flanksource/telltale/pkg/proxy/signin"
)

// Options are what differs between the places that it runs in.
type Options struct {
	*callers.Environment
	// Policies are those of the moment, which must have been validated.
	Policies func(ctx context.Context) ([]access.AccessPolicy, error)
	// Transform evaluates CEL.
	Transform func(ctx context.Context, expression string, variables map[string]jsontext.Value) (jsontext.Value, error)
	// GitHub makes the tokens of GitHub Apps.
	GitHub credential.Issuer
	// Clusters finds one by its name. Without it, CLUSTERS has them.
	Clusters func(name string) (kubernetes.Cluster, error)
}

// Broker is the access broker as an http.Handler.
type Broker struct {
	// Issuers are what it opens roles with.
	Issuers access.Issuers
	grants  *broker.Broker
	people  *signin.Server
	issuer  *issuer.Issuer
	api     http.Handler
}

func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case issuer.Handles(r.URL.Path):
		b.issuer.ServeHTTP(w, r)
	case b.people != nil && signin.Handles(r.URL.Path):
		b.people.ServeHTTP(w, r)
	default:
		b.api.ServeHTTP(w, r)
	}
}

// Ready reads the tables and what the sign-in provider publishes.
func (b *Broker) Ready(ctx context.Context) error {
	if b.people == nil {
		return b.grants.Ready(ctx)
	}
	return errors.Join(b.grants.Ready(ctx), b.people.Ready(ctx))
}

// New is a broker with the settings of its environment.
func New(o Options) (*Broker, error) {
	administrators, err := administrators(o.Setting("ADMINISTRATORS"))
	if err != nil {
		return nil, err
	}
	platforms, err := o.Issuers()
	if err != nil {
		return nil, err
	}
	options, err := o.People()
	if err != nil {
		return nil, err
	}
	// Anybody has an account with a public provider.
	if options != nil && len(options.Provider.Require) == 0 {
		return nil, errors.New(`SIGN_IN: say whose people may sign in with "require", such as {"hd": "example.com"}`)
	}
	var database *sql.DB
	var address string
	if options != nil {
		address, database = options.Address, options.Database
	} else {
		address = o.Setting("BROKER_ADDRESS")
		if address == "" {
			return nil, errors.New("BROKER_ADDRESS is required when SIGN_IN is not set")
		}
		connector, err := o.Database()
		if err != nil {
			return nil, err
		}
		database = sql.OpenDB(connector)
	}
	signer, err := signing(o.Environment, address, options != nil)
	if err != nil {
		return nil, err
	}
	credentials, err := issuers(o, signer)
	if err != nil {
		return nil, err
	}
	grants, err := broker.New(broker.Options{
		Database: database, Transform: o.Transform, Opens: credentials.Opens, Policies: o.Policies,
		Administers: func(_ context.Context, caller *identity.Caller) (bool, error) {
			return slices.ContainsFunc(administrators, func(one policy.Principal) bool { return one.Matches(caller) }), nil
		},
	})
	if err != nil {
		return nil, err
	}
	b := &Broker{Issuers: credentials, grants: grants, issuer: signer}
	if options != nil {
		if options.Groups, err = o.Groups(func(_ context.Context, audience string) (string, error) {
			return signer.Sign(issuer.Token{Subject: "service:groups", Audience: audience, Until: time.Now().Add(5 * time.Minute)})
		}); err != nil {
			return nil, err
		}
		options.Exchange = func(w http.ResponseWriter, r *http.Request) { b.api.ServeHTTP(w, r) }
		if b.people, err = signIn(options, grants); err != nil {
			return nil, err
		}
	}
	b.api, err = b.serve(o, address, platforms)
	return b, err
}

// workload is whose token one of the platforms signed, for the API.
func (o Options) workload(platforms []identity.Config, token string) (*identity.Caller, error) {
	caller, err := o.Workload(platforms, token)
	return caller, unavailable(err)
}

func unavailable(err error) error {
	if errors.Is(err, callers.ErrOutage) {
		return api.Unavailable(err)
	}
	return err
}

func (b *Broker) deliver(ctx context.Context, caller *identity.Caller, lease *broker.Lease) (*credential.Issued, error) {
	return b.Issuers.Issue(ctx, access.Wanted{Role: &lease.Role, Rules: lease.Rules, Access: lease.Grant.Access, Holder: caller, Until: lease.Until})
}

// signIn is the sign-in of people, for the broker's API alone.
func signIn(options *signin.Options, grants *broker.Broker) (*signin.Server, error) {
	commandLine := api.CommandLine(options.Address)
	options.Purpose, options.Lifetime = "ask for access as you", 12*time.Hour
	options.Client = func(_ context.Context, id string) (*oauth.Client, error) {
		if id != commandLine.ID {
			return nil, errors.New("only telltale's command line can sign in here")
		}
		return &commandLine, nil
	}
	options.Server = func(_ context.Context, name string) (bool, error) { return name == api.Audience, nil }
	// A sign-in gives nothing by itself, and approvers need one too, who may have
	// no role of their own.
	options.Permits = func(_ context.Context, caller *identity.Caller, _ string) (bool, error) {
		verified, _ := caller.Claims["email_verified"].(bool)
		return verified, nil
	}
	options.Proof = func(r *http.Request) (string, error) { return grants.Prove(r, options.Address, "") }
	people, err := signin.New(*options)
	if err != nil {
		return nil, fmt.Errorf("SIGN_IN: %w", err)
	}
	return people, nil
}

func (b *Broker) serve(o Options, address string, platforms []identity.Config) (http.Handler, error) {
	challenge := "Bearer"
	if b.people != nil {
		challenge = b.people.Challenge(api.Audience)
	}
	return api.New(api.Options{
		Broker: b.grants, Address: address, Challenge: challenge, Log: func(entry api.Entry) { o.Log(entry) },
		Deliver: b.deliver,
		Verify: func(ctx context.Context, token string) (*identity.Caller, string, error) {
			verify := func() (*identity.Caller, error) { return o.workload(platforms, token) }
			if b.people != nil && signin.Issued(token) {
				verify = func() (*identity.Caller, error) {
					caller, err := b.people.Caller(ctx, token, api.Audience)
					return caller, unavailable(err)
				}
			}
			caller, err := verify()
			if err != nil {
				return nil, "", err
			}
			return caller, caller.Key, nil
		},
	})
}

// signing is the issuer whose key is SIGNING_KEY. OTHER_SIGNING_KEY is published
// beside it, for the time that one replaces the other.
func signing(e *callers.Environment, address string, people bool) (*issuer.Issuer, error) {
	names := []string{"SIGNING_KEY"}
	if other := "OTHER_SIGNING_KEY"; e.Has(other) {
		names = append(names, other)
	}
	var keys []*rsa.PrivateKey
	for _, name := range names {
		text, err := e.Secret(name)
		if err != nil {
			return nil, err
		}
		key, err := issuer.ParseKey(text)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		keys = append(keys, key)
	}
	endpoint := oauth.NewServerMetadata(address, false)
	if !people {
		endpoint.GrantTypes = nil
	}
	return issuer.New(issuer.Options{Address: address, Keys: keys, TokenEndpoint: endpoint.TokenEndpoint, GrantTypes: append(endpoint.GrantTypes, oauth.GrantTypeExchange)})
}

// clusters make tokens for those that policies name, which CLUSTERS describes.
func (o Options) clusters(signer *issuer.Issuer) (*kubernetes.Issuer, error) {
	if o.Clusters != nil {
		return &kubernetes.Issuer{Signer: signer, Find: o.Clusters}, nil
	}
	clusters := map[string]kubernetes.Cluster{}
	if raw := o.Setting("CLUSTERS"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &clusters, json.RejectUnknownMembers(true)); err != nil {
			return nil, err
		}
	}
	return kubernetes.NewIssuer(signer, clusters)
}

// issuers make credentials for each type that can be given away. GCP_PROVIDER is who
// trusts the broker in Google Cloud.
func issuers(o Options, signer *issuer.Issuer) (access.Issuers, error) {
	var none access.Issuers
	tokens, err := o.clusters(signer)
	if err != nil {
		return none, fmt.Errorf("CLUSTERS: %w", err)
	}
	made := access.Issuers{Install: map[string]credential.Issuer{
		aws.Type:        aws.Issuer{Signer: signer, Transport: o.Outside},
		gcp.Type:        gcp.Issuer{Signer: signer, Federation: gcp.Federation{Provider: o.Setting("GCP_PROVIDER"), Transport: o.Outside}},
		github.Type:     o.GitHub,
		kubernetes.Type: tokens,
		oidc.Type:       oidc.Issuer{Signer: signer, Transport: o.Outside},
	}}
	if address := o.Setting("GATEWAY"); address != "" {
		if made.Gateway, err = access.NewGateway(signer, address); err != nil {
			return none, fmt.Errorf("GATEWAY: %w", err)
		}
	}
	return made, nil
}

// administrators are ADMINISTRATORS: who can change the policies or deploy the
// broker. They may not confirm a privileged role for themselves, so there is no
// going without them.
func administrators(raw string) ([]policy.Principal, error) {
	if raw == "" {
		return nil, errors.New("ADMINISTRATORS is not set")
	}
	var listed []policy.Principal
	if err := json.Unmarshal([]byte(raw), &listed, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("ADMINISTRATORS: %w", err)
	}
	if len(listed) == 0 {
		return nil, errors.New("ADMINISTRATORS: there are none")
	}
	for i, one := range listed {
		if err := one.Validate(); err != nil {
			return nil, fmt.Errorf("ADMINISTRATORS[%d]: %w", i, err)
		}
	}
	return listed, nil
}
