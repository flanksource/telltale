package remote

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Waiting is a draft that somebody can sign, in short.
type Waiting struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Of     string `json:"of"`
	About  string `json:"about,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Changes are what a list of administrators changes.
	Changes []string `json:"changes,omitempty"`
	// Signed are only those whose signature was checked.
	Signed []string `json:"signed"`
	Waits  string   `json:"waits,omitempty"`
}

// NewWaiting says what a draft is, and what it still needs.
func NewWaiting(state *vault.State, signed *vault.Signed) (*Waiting, error) {
	statement, err := signed.Statement()
	if err != nil {
		return nil, err
	}
	_, organization, err := ledger.ParseOrigin(statement.Ledger)
	if err != nil {
		return nil, err
	}
	one := &Waiting{ID: signed.ID(), Kind: string(statement.Kind), Of: organization}
	one.About, one.Reason = about(statement)
	if statement.Kind == vault.KindAdministrators {
		var next vault.Administrators
		if err := statement.Read(vault.KindAdministrators, &next); err != nil {
			return nil, err
		}
		one.Changes = next.Changes(state.Administration(organization))
	}
	if err := state.Genuine(signed); err != nil {
		one.Signed, one.Waits = []string{}, err.Error()
		return one, nil
	}
	for _, signature := range signed.Signatures {
		one.Signed = append(one.Signed, signature.By)
	}
	if err := state.Enough(signed); err != nil {
		one.Waits = err.Error()
	}
	return one, nil
}

func about(statement *vault.Statement) (is, reason string) {
	var body struct {
		Organization, Name, Person, Secret, Trip, Reason string
		Policy                                           json.RawMessage
	}
	if json.Unmarshal(statement.Body, &body) != nil {
		return "", ""
	}
	switch statement.Kind {
	case vault.KindMember:
		is = strings.TrimSpace(body.Organization + "/" + body.Name + " " + body.Person)
	case vault.KindAdministrators:
		var next vault.Administrators
		if statement.Read(vault.KindAdministrators, &next) == nil {
			is = next.String()
		}
	case vault.KindEnvelope:
		is = body.Secret
	case vault.KindClear:
		is = body.Trip
	case vault.KindPolicy:
		var p vault.Policy
		if statement.Read(vault.KindPolicy, &p) == nil {
			is = fmt.Sprintf("%s, revision %d", p.Policy.Name, p.Policy.Spec.Revision)
		}
	}
	return is, body.Reason
}
