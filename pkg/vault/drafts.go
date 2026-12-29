package vault

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/flanksource/telltale/pkg/vault/ledger"
)

// Signers are the organizations whose administrators have to sign a draft.
func (s *State) Signers(signed *Signed) ([]string, error) {
	statement, err := signed.Statement()
	if err != nil {
		return nil, err
	}
	_, organization, err := ledger.ParseOrigin(statement.Ledger)
	if err != nil {
		return nil, err
	}
	switch statement.Kind {
	case KindAdministrators, KindMember, KindEnvelope, KindNetwork:
		return []string{organization}, nil
	case KindPolicy:
		var body Policy
		if err := statement.Read(KindPolicy, &body); err != nil {
			return nil, err
		}
		return s.Owners(&body.Policy), nil
	case KindClear:
		var body Clear
		if err := statement.Read(KindClear, &body); err != nil {
			return nil, err
		}
		trip := s.Trips[body.Trip]
		if trip == nil {
			return nil, fmt.Errorf("there is no trip %s that is not cleared", body.Trip)
		}
		return s.Affected(trip.Body.Vault), nil
	}
	return nil, fmt.Errorf("a %s is not something that administrators sign together", statement.Kind)
}

// Genuine checks every signature of a draft, which can come from a hub.
func (s *State) Genuine(signed *Signed) error {
	statement, err := signed.Statement()
	if err != nil {
		return err
	}
	_, organization, err := ledger.ParseOrigin(statement.Ledger)
	if err != nil {
		return err
	}
	_, _, err = s.Authenticate(organization, signed)
	return err
}

// Enough checks that a draft has every signature that it needs, and no wrong one.
func (s *State) Enough(signed *Signed) error {
	if err := s.Genuine(signed); err != nil {
		return err
	}
	organizations, err := s.Signers(signed)
	if err != nil {
		return err
	}
	return s.agreed(signed, organizations, now)
}

// Administrators are those of an organization, as organization/name, and how many
// of them have to sign.
func (s *State) Administrators(organization string) (names []string, need int) {
	is := s.Administration(organization)
	for _, admin := range is.Admins {
		names = append(names, organization+"/"+admin.Name)
	}
	return names, is.Need
}

// Took reports whether a statement counts already.
func (s *State) Took(id string) bool { return s.seen[id] }

// Enrolment is the statement that enrolled a member with this digest, or nil. A
// member that is suspended or was enrolled again has none by its old digest.
func (s *State) Enrolment(digest string) *Signed {
	for _, member := range s.Members {
		if member.Digest == digest && member.Suspended == "" {
			return member.signed
		}
	}
	return nil
}

// Joined checks for a device that enough administrators of its organization
// enrolled it as it is.
func (s *State) Joined(member *Member, signed *Signed) error {
	statement, err := s.Vouched(member.Organization, signed)
	if err != nil {
		return err
	}
	var enrolled Member
	if err := statement.Read(KindMember, &enrolled); err != nil {
		return err
	}
	want, err := member.Digest()
	if err != nil {
		return err
	}
	if got, err := enrolled.Digest(); err != nil || got != want {
		return errors.Join(err, fmt.Errorf("%s was enrolled with other keys or another name", member.ID()))
	}
	return nil
}

// NextNetwork is the network that administrators changed this one to. No ledger
// that is known can become another one or go away, whoever signs: a device that
// believed that could be shown another history. Since is when the network of now
// was signed.
func (s *State) NextNetwork(organization string, signed *Signed, since time.Time) (*Network, time.Time, error) {
	statement, _, err := s.Authenticate(organization, signed)
	if err != nil {
		return nil, since, err
	}
	var next Network
	if err := statement.Read(KindNetwork, &next); err != nil {
		return nil, since, err
	}
	if err := s.agreed(signed, []string{organization}, now); err != nil {
		return nil, since, err
	}
	if !statement.At.After(since) {
		return nil, since, errors.New("the network is not newer than the one that is known")
	}
	return s.Complete(&next), statement.At, s.network.Becomes(&next)
}

// Becomes checks what a network may change to.
func (n *Network) Becomes(next *Network) error {
	if err := next.Validate(); err != nil {
		return err
	}
	for _, o := range n.Organizations {
		_, name, err := ledger.ParseOrigin(o.Ledger.Origin)
		if err != nil {
			return err
		}
		if other := next.Find(name); other == nil || other.Ledger != o.Ledger {
			return fmt.Errorf("the ledger of %s would be another one, or be gone", name)
		}
	}
	if (n.Emulated == nil) != (next.Emulated == nil) || n.Emulated != nil && *n.Emulated != *next.Emulated {
		return errors.New("the roots that stand in for AWS's and Apple's would change")
	}
	return nil
}

// Add gives this network with the organizations of another one, which are new or
// as they are known. It takes who administers a known one from there, if that goes
// further.
func (n *Network) Add(others *Network) (*Network, error) {
	next := *n
	next.Organizations = slices.Clone(n.Organizations)
	for _, o := range others.Organizations {
		at := slices.IndexFunc(next.Organizations, func(known Organization) bool { return known.Ledger == o.Ledger })
		if at < 0 {
			next.Organizations = append(next.Organizations, o)
			continue
		}
		known := &next.Organizations[at]
		for i := range min(len(known.Administrators), len(o.Administrators)) {
			if known.Administrators[i].Digest != o.Administrators[i].Digest {
				return nil, fmt.Errorf("the two say otherwise who administers %s since change %d", o.Ledger.Origin, i+1)
			}
		}
		if len(o.Administrators) > len(known.Administrators) {
			known.Administrators = o.Administrators
		}
	}
	return &next, n.Becomes(&next)
}
