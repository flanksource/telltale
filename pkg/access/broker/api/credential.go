package api

import "net/http"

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
	lease, err := s.Broker.Use(ctx, by.caller, g, by.device)
	if err != nil {
		return nil, err
	}
	made, err := s.Deliver(ctx, by.caller, lease)
	if err != nil {
		return nil, &problem{status: http.StatusBadGateway, text: "there is no credential: " + err.Error()}
	}
	return made, nil
}
