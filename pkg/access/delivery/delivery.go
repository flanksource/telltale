// Package delivery makes the credential that a grant opens its target with. It
// holds no key of any cloud or cluster: they trust what the issuer signs. GitHub
// does not, so the keys of its Apps are read as they are needed.
//
// It asks the clouds itself. The holder of a grant could leave out the limits of
// their role.
package delivery

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/broker/api"
	"github.com/flanksource/telltale/pkg/access/issuer"
	"github.com/flanksource/telltale/pkg/proxy/identity"
)

// Cluster is where a Kubernetes cluster is, which trusts the issuer.
type Cluster struct {
	// Server is the https address of its API server.
	Server string `json:"server"`
	// CA is the certificate of who signed the server's, in PEM. Without it, that
	// must be a public one.
	CA string `json:"ca,omitempty"`
}

// Options are what a delivery is made of.
type Options struct {
	Issuer *issuer.Issuer
	// Clusters are those that roles name.
	Clusters map[string]Cluster
	// Apps are the GitHub Apps that roles name as their credential.
	Apps map[string]App
	// Transport must keep nothing.
	Transport http.RoundTripper
}

// Delivery makes credentials.
type Delivery struct{ Options }

// New is a delivery to the clusters of options, and to every AWS account.
func New(options Options) (*Delivery, error) {
	if options.Issuer == nil || options.Transport == nil {
		return nil, errors.New("the delivery of credentials needs an issuer and a way to reach clouds")
	}
	for name, cluster := range options.Clusters {
		if at, err := url.Parse(cluster.Server); err != nil || at.Scheme != "https" || at.Host == "" || at.User != nil {
			return nil, fmt.Errorf("cluster %q: its server must be an https address", name)
		}
		if cluster.CA != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(cluster.CA)) {
			return nil, fmt.Errorf("cluster %q: its ca is not a certificate in PEM", name)
		}
	}
	for name, app := range options.Apps {
		if err := app.validate(); err != nil {
			return nil, fmt.Errorf("the GitHub App %q: %w", name, err)
		}
	}
	return &Delivery{options}, nil
}

// Check refuses policies with a role that gives away the credential of a cluster
// that is not among Clusters, or of a GitHub App that is not among Apps.
func (d *Delivery) Check(policies []access.AccessPolicy) error {
	var errs []error
	for _, policy := range policies {
		for _, role := range policy.Spec.Roles {
			if !role.Gives(access.Install) {
				continue
			}
			var err error
			switch {
			case role.Kubernetes != nil:
				_, err = d.cluster(role.Kubernetes.Cluster)
			case role.GitHub != nil && role.GitHub.App != nil:
				_, err = d.app(role.GitHub.App.Credential)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("role %s: %w", role.Name, err))
			}
		}
	}
	return errors.Join(errs...)
}

func (d *Delivery) cluster(name string) (Cluster, error) {
	cluster, found := d.Clusters[name]
	if !found {
		return Cluster{}, fmt.Errorf("cluster %q is not one that this broker knows", name)
	}
	return cluster, nil
}

// Deliver makes the credential of a lease. Its errors hold no secret.
func (d *Delivery) Deliver(ctx context.Context, caller *identity.Caller, lease *broker.Lease) (*api.Credential, error) {
	subject, err := issuer.Subject(lease.Grant.Role, caller)
	if err != nil {
		return nil, err
	}
	made := &api.Credential{Role: lease.Grant.Role, Expires: lease.Until}
	switch token := (issuer.Token{Subject: subject, Until: lease.Until}); {
	case lease.Target.AWS != nil:
		token.Audience = audienceSTS
		made.AWS, err = d.assume(ctx, *lease.Target.AWS, token, sessionName(caller))
	case lease.Target.Kubernetes != nil:
		token.Groups = []string{"telltale:" + lease.Grant.Role}
		made.Kubernetes, err = d.kubernetes(lease.Target.Kubernetes.Cluster, token)
	case lease.Target.GitHub != nil && lease.Target.GitHub.App != nil:
		var ends time.Time
		if made.GitHub, ends, err = d.github(ctx, *lease.Target.GitHub.App); err == nil && ends.Before(made.Expires) {
			made.Expires = ends
		}
	default:
		return nil, fmt.Errorf("this broker cannot make the credential of role %s yet", lease.Grant.Role)
	}
	if err != nil {
		return nil, err
	}
	return made, nil
}

// kubernetes signs for one cluster alone, or a token for staging would open
// production too.
func (d *Delivery) kubernetes(name string, token issuer.Token) (*api.Kubernetes, error) {
	cluster, err := d.cluster(name)
	if err != nil {
		return nil, err
	}
	token.Audience = "telltale:" + name
	signed, err := d.Issuer.Sign(token)
	if err != nil {
		return nil, err
	}
	return &api.Kubernetes{Cluster: name, Server: cluster.Server, CA: cluster.CA, Token: signed}, nil
}
