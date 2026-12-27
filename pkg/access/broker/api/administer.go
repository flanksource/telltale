package api

import (
	"net/http"
	"time"

	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/access/credential"
)

// administration is where administrators of the policies see and end what others
// have. The broker refuses everybody else there.
const administration = "/admin"

// Held is a grant as an administrator sees it. A table has only what one ends it
// by, since a terminal has no room for more.
type Held struct {
	ID string `json:"id" pretty:"label=ID"`
	// Person is an email, or a subject where there is none.
	Person  string            `json:"person" pretty:"label=Person"`
	Issuer  string            `json:"issuer" pretty:"hide"`
	Subject string            `json:"subject" pretty:"hide"`
	Device  string            `json:"device" pretty:"label=Device"`
	Policy  string            `json:"policy" pretty:"hide"`
	Role    string            `json:"role" pretty:"label=Role"`
	State   broker.State      `json:"state" pretty:"label=State"`
	Access  credential.Access `json:"access" pretty:"hide"`
	Reason  string            `json:"reason" pretty:"hide"`
	Ends    time.Time         `json:"ends" pretty:"label=Ends"`
}

// Ended is what an administrator ended, with how many sign-ins.
type Ended struct {
	Grants  []Held `json:"grants"`
	SignIns int64  `json:"signIns"`
}

func holdings(grants []broker.Grant) []Held {
	shown := make([]Held, len(grants))
	for i, g := range grants {
		person, _ := g.Requester.Claims["email"].(string)
		if person == "" {
			person = g.Requester.Subject
		}
		shown[i] = Held{ID: g.ID, Person: person, Issuer: g.Requester.Provider, Subject: g.Requester.Subject, Device: g.Device,
			Policy: g.Policy, Role: g.Role, State: g.State, Access: g.Access, Reason: g.Reason, Ends: g.Ends.UTC()}
	}
	return shown
}

func (s *server) everybodys(r *http.Request, by who) (any, error) {
	query := r.URL.Query()
	for name, values := range query {
		if name != "person" && name != "device" || len(values) != 1 || values[0] == "" {
			return nil, malformed("ask for the grants of one person, one device or both")
		}
	}
	grants, err := s.Broker.Everybodys(r.Context(), by.caller, broker.Whose{Person: query.Get("person"), Device: query.Get("device")})
	return holdings(grants), err
}

func (s *server) revokeAll(r *http.Request, by who) (any, error) {
	var whose broker.Whose
	if err := body(r, &whose, "whose grants to end"); err != nil {
		return nil, err
	}
	ended, err := s.Broker.RevokeAll(r.Context(), by.caller, whose)
	if err != nil {
		return nil, err
	}
	return Ended{Grants: holdings(ended.Grants), SignIns: ended.SignIns}, nil
}
