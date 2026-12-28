// Package kubernetes opens clusters that trust the broker as an OpenID Connect
// issuer. It leaves out client-go, which a Worker has no room for.
package kubernetes

import (
	"context"
	"crypto/x509"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"regexp"

	"github.com/flanksource/telltale/pkg/access/credential"
	"github.com/flanksource/telltale/pkg/access/issuer"
)

// Type is its name in Cedar actions and credentials.
const Type = "k8s"

// Field is its name in policies and credentials.
const Field = "kubernetes"

// Role is a cluster that accepts telltale's tokens, whose groups its RBAC binds to
// a role.
type Role struct {
	Cluster     string   `json:"cluster" clicky:"required,title=Cluster,desc=Name of the cluster in the broker"`
	ClusterRole string   `json:"clusterRole,omitempty" clicky:"title=Cluster role,desc=The ClusterRole that the cluster gives to the group of this role; set this or role"`
	Role        string   `json:"role,omitempty" clicky:"title=Role,desc=A role in each of the namespaces"`
	Namespaces  []string `json:"namespaces,omitempty" clicky:"title=Namespaces,desc=The only namespaces it covers; required with role"`
}

var namespaceName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func (r *Role) Validate() error {
	errs := []error{credential.Blank("cluster", r.Cluster)}
	if credential.Count(r.ClusterRole != "", r.Role != "") != 1 {
		errs = append(errs, errors.New("set exactly one of clusterRole or role"))
	}
	if r.Role != "" || len(r.Namespaces) > 0 {
		errs = append(errs, credential.List{Field: "namespaces", Values: r.Namespaces, Valid: namespaceName.MatchString, Want: "a namespace"}.Check())
	}
	return errors.Join(errs...)
}

// Supports has no gateway: clusters are on private networks, which one on the
// internet cannot reach.
func (r *Role) Supports() credential.Support {
	support := credential.Support{Access: []credential.Access{credential.LocalProxy, credential.Install, credential.InstallAuto}}
	if r.ClusterRole == "cluster-admin" {
		support.Privileged = "cluster-admin can do everything"
	}
	return support
}

// Cluster is where one is, which trusts the issuer.
type Cluster struct {
	// Server is the https address of its API server.
	Server string `json:"server" clicky:"required,desc=The https address of its API server"`
	// CA is the certificate of who signed the server's, in PEM. Without it, that
	// must be a public one.
	CA string `json:"ca,omitempty" clicky:"desc=The certificate in PEM of who signed the server's; empty needs a public one"`
}

// Validate refuses a cluster that no token could be sent to safely.
func (c Cluster) Validate() error {
	if at, err := url.Parse(c.Server); err != nil || at.Scheme != "https" || at.Host == "" || at.User != nil {
		return errors.New("its server must be an https address")
	}
	if c.CA != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(c.CA)) {
		return errors.New("its ca is not a certificate in PEM")
	}
	return nil
}

// Issuer signs tokens for the clusters that it knows.
type Issuer struct {
	Signer *issuer.Issuer
	// Find is a cluster by its name, as it is now, which has been validated.
	Find func(name string) (Cluster, error)
}

// token is what one cluster takes.
type token struct {
	Cluster string `json:"cluster"`
	Server  string `json:"server"`
	CA      string `json:"ca,omitempty"`
	Token   string `json:"token"`
}

// NewIssuer knows the same clusters for as long as it runs.
func NewIssuer(signer *issuer.Issuer, clusters map[string]Cluster) (*Issuer, error) {
	for name, cluster := range clusters {
		if err := cluster.Validate(); err != nil {
			return nil, fmt.Errorf("cluster %q: %w", name, err)
		}
	}
	return &Issuer{Signer: signer, Find: func(name string) (Cluster, error) {
		cluster, found := clusters[name]
		if !found {
			return Cluster{}, Unknown(name)
		}
		return cluster, nil
	}}, nil
}

// Unknown is the error for a cluster that there is not.
func Unknown(name string) error {
	return fmt.Errorf("cluster %q is not one that this broker knows", name)
}

func (i *Issuer) Check(role credential.Role) error {
	_, err := i.Find(role.(*Role).Cluster)
	return err
}

func (i *Issuer) Issue(_ context.Context, lease credential.Lease) (*credential.Issued, error) {
	name := lease.Role.(*Role).Cluster
	cluster, err := i.Find(name)
	if err != nil {
		return nil, err
	}
	subject, err := issuer.Subject(lease.Name, lease.Caller)
	if err != nil {
		return nil, err
	}
	// For that cluster alone, or a token for staging would open production too.
	signed, err := i.Signer.Sign(issuer.Token{Subject: subject, Audience: issuer.AudienceOwn + name, Groups: []string{"telltale:" + lease.Name}, Until: lease.Until})
	if err != nil {
		return nil, err
	}
	return credential.New(lease, Field, token{Cluster: name, Server: cluster.Server, CA: cluster.CA, Token: signed})
}

type named struct {
	Name    string         `json:"name"`
	Cluster map[string]any `json:"cluster,omitempty"`
	User    map[string]any `json:"user,omitempty"`
	Context map[string]any `json:"context,omitempty"`
}

// Installer writes one kubeconfig with a context for each role, named by it. The
// first is the current one.
type Installer struct{}

func (Installer) Usage() credential.Usage {
	return credential.Usage{Gives: "KUBECONFIG, a file that is deleted afterwards", Several: "A context for each, named as its role. The first is the current one"}
}

func (Installer) Install(issued []credential.Issued, _ credential.Options) (*credential.Installation, error) {
	var clusters, users, contexts []named
	for _, one := range issued {
		made, err := credential.Read[token](one)
		if err != nil {
			return nil, err
		}
		cluster := map[string]any{"server": made.Server}
		if made.CA != "" {
			cluster["certificate-authority-data"] = []byte(made.CA)
		}
		clusters = append(clusters, named{Name: one.Role, Cluster: cluster})
		users = append(users, named{Name: one.Role, User: map[string]any{"token": made.Token}})
		contexts = append(contexts, named{Name: one.Role, Context: map[string]any{"cluster": one.Role, "user": one.Role}})
	}
	// kubectl reads JSON as well as YAML, and no token from its environment.
	config, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Config", "clusters": clusters, "users": users, "contexts": contexts, "current-context": issued[0].Role}, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("write a kubeconfig: %w", err)
	}
	return &credential.Installation{Files: []credential.File{{Variable: "KUBECONFIG", Name: "kubeconfig", Content: config}}}, nil
}
