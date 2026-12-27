package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/flanksource/telltale/pkg/access"
	"github.com/flanksource/telltale/pkg/access/broker"
)

// Credential is what a grant opens its target with, until Expires. It has the
// one field that its target needs.
type Credential struct {
	Role       string      `json:"role"`
	Expires    time.Time   `json:"expires"`
	AWS        *AWS        `json:"aws,omitempty"`
	Kubernetes *Kubernetes `json:"kubernetes,omitempty"`
	GitHub     *GitHub     `json:"github,omitempty"`
}

// AWS is a session of an IAM role.
type AWS struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken"`
	Region          string `json:"region"`
}

// Kubernetes is a token that one cluster takes.
type Kubernetes struct {
	Cluster string `json:"cluster"`
	Server  string `json:"server"`
	// CA is in PEM, or empty when the server's certificate is a public one.
	CA    string `json:"ca,omitempty"`
	Token string `json:"token"`
}

// GitHub is a token of a GitHub App, for the repositories and permissions of the
// role. GitHub itself ends it after an hour, which can be later than Expires.
type GitHub struct {
	Token string `json:"token"`
}

// credential starts to use a grant or goes on using it, and answers with what it
// is used with. Only a grant for install gives that to its holder.
func (s *server) credential(r *http.Request, by who) (any, error) {
	ctx, id := r.Context(), r.PathValue("id")
	g, err := s.Broker.Find(ctx, by.caller, id)
	if err != nil {
		return nil, err
	}
	if g.Access != access.Install {
		return nil, &problem{status: http.StatusForbidden, text: "the grant does not give its credential away: ask for the role with access install, if it has that"}
	}
	lease, err := s.lease(r, by, g)
	if err != nil {
		return nil, err
	}
	made, err := s.Deliver(ctx, by.caller, lease)
	if err != nil {
		return nil, &problem{status: http.StatusBadGateway, text: "there is no credential: " + err.Error()}
	}
	return made, nil
}

func (s *server) lease(r *http.Request, by who, g *broker.Grant) (*broker.Lease, error) {
	ctx := r.Context()
	if g.State != broker.Active {
		lease, err := s.Broker.Redeem(ctx, by.caller, g.ID, by.device)
		if err == nil || !errors.Is(err, broker.ErrRefused) {
			return lease, err
		}
		// Another command of theirs may have been first.
		if now, found := s.Broker.Find(ctx, by.caller, g.ID); found != nil || now.State != broker.Active {
			return nil, err
		}
	}
	return s.Broker.Renew(ctx, by.caller, g.ID, by.device)
}
