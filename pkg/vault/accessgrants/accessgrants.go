// Package accessgrants connects the access broker to a vault network: the
// devices of people are its second factor, and their approvals its answers.
package accessgrants

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/flanksource/telltale/pkg/access/broker"
	"github.com/flanksource/telltale/pkg/vault"
)

// KindStep is a device's agreement to one step of a grant. It is in no ledger.
const KindStep vault.Kind = "access-step"

const (
	// fresh is how old an answer can be.
	fresh = 5 * time.Minute
	// ahead is how far a device's clock may be in front.
	ahead = time.Minute
)

type step struct {
	Action string `json:"action"`
	Grant  string `json:"grant"`
	Policy string `json:"policy"`
	Role   string `json:"role"`
}

func of(action string, grant broker.Grant) step {
	return step{Action: action, Grant: grant.ID, Policy: grant.Policy, Role: grant.Role}
}

// Answer signs a step on a person's device, which asks for a finger or a face.
func Answer(node *vault.Node, action string, grant broker.Grant) ([]byte, error) {
	signed, err := vault.NewSigned(KindStep, node.Origin(), node.Now(), nil, of(action, grant))
	if err != nil {
		return nil, err
	}
	if err := signed.Sign(node.Signer); err != nil {
		return nil, err
	}
	return json.Marshal(signed)
}

// Verify is for the broker's Options: an enrolled device of the caller has to
// have signed this action on this grant, just now. Person gives the organization
// and the name that the vault knows a caller by: another organization can have
// somebody of the same name.
func Verify(node *vault.Node, person func(broker.Step) (organization, name string)) func(context.Context, broker.Step) error {
	return func(ctx context.Context, s broker.Step) error {
		var signed vault.Signed
		if err := json.Unmarshal(s.Answer, &signed); err != nil {
			return fmt.Errorf("the answer: %w", err)
		}
		if len(signed.Signatures) != 1 {
			return errors.New("one device signs an answer")
		}
		state, err := node.Sync(ctx)
		if err != nil {
			return err
		}
		statement, by, err := state.Authenticate(vault.Signer{Name: signed.Signatures[0].By}.Organization(), &signed)
		if err != nil {
			return err
		}
		device := state.Members[by]
		organization, who := person(s)
		switch {
		case device == nil || device.Role != vault.RoleDevice:
			return fmt.Errorf("%s is not a device", by)
		case device.Suspended != "":
			return fmt.Errorf("%s is suspended: %s", by, device.Suspended)
		case who == "" || device.Person != who || device.Organization != organization:
			return fmt.Errorf("%s is not a device of theirs", by)
		}
		if err := state.Current(organization, node.Now()); err != nil {
			return fmt.Errorf("whether %s is suspended is unknown: %w", by, err)
		}
		if age := node.Now().Sub(statement.At); age > fresh || age < -ahead {
			return errors.New("the answer is not of now")
		}
		var got step
		if err := statement.Read(KindStep, &got); err != nil {
			return err
		}
		if got != of(s.Action, s.Grant) {
			return errors.New("the answer is to something else")
		}
		return nil
	}
}

// Alert is for the broker's Options: it tells a push service that a grant
// waits. That learns its ID and nothing else. Devices fetch the rest.
func Alert(client *http.Client, url string) func(context.Context, broker.Grant) error {
	return func(ctx context.Context, grant broker.Grant) error {
		body, err := json.Marshal(map[string]string{"grant": grant.ID})
		if err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			return err
		}
		if err := response.Body.Close(); err != nil {
			return err
		}
		if response.StatusCode/100 != 2 {
			return fmt.Errorf("the push service answers with status %d", response.StatusCode)
		}
		return nil
	}
}
