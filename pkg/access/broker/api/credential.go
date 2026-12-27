package api

import (
	"errors"
	"net/http"

	"github.com/flanksource/telltale/pkg/access/broker"
)

// credential starts to use a grant or goes on using it, and answers with what it
// is used with, where the broker has that for the grant's access.
func (s *server) credential(r *http.Request, by who) (any, error) {
	ctx, id := r.Context(), r.PathValue("id")
	g, err := s.Broker.Find(ctx, by.caller, id)
	if err != nil {
		return nil, err
	}
	if _, opens, err := s.Broker.Usable(ctx, g); err != nil {
		return nil, err
	} else if !opens && g.State.Usable() {
		return nil, &problem{status: http.StatusForbidden, text: "this broker has nothing to use the grant with: ask for the role again if it has changed, or with another access"}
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
