// Package provision makes what a cloud vault needs in an account of AWS or Azure,
// from a template and what the vault's policy asks for. What it would change can be
// seen first.
package provision

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Need is what policies ask of one of its cloud vaults.
type Need struct {
	// Releases may use the vault's key.
	Releases []policy.Measurement
	// Days is how long nobody can delete the logs.
	Days int
}

// Needs are those of a vault. It has to satisfy every trust that a policy applies to
// it, and every policy that names it, since observers check it for each.
func Needs(vault string, policies ...*policy.VaultPolicy) (*Need, error) {
	var need *Need
	for _, p := range policies {
		trusts, err := trustsOf(p, vault)
		if err != nil {
			return nil, err
		}
		for _, trust := range trusts {
			need = need.and(trust)
		}
	}
	if need == nil {
		return nil, errors.New("there is no policy")
	}
	if len(need.Releases) == 0 {
		return nil, fmt.Errorf("the trusts of %s have no release in common", vault)
	}
	return need, nil
}

// Vaults are the names that every policy has as a cloud vault. A holder in one of the
// groups can also be a phone, which a policy does not tell apart.
func Vaults(policies ...*policy.VaultPolicy) []string {
	var names []string
	for i, p := range policies {
		if i == 0 {
			names = p.Members()
		}
		names = slices.DeleteFunc(names, func(name string) bool {
			_, err := trustsOf(p, name)
			return err != nil
		})
	}
	// Those that use a secret, or witness a ledger, are never phones.
	slices.SortStableFunc(names, func(a, b string) int { return cloudOnly(policies, b) - cloudOnly(policies, a) })
	return names
}

func cloudOnly(policies []*policy.VaultPolicy, name string) int {
	for _, p := range policies {
		if slices.Contains(p.Spec.Executors.Members, name) || p.Spec.Witnesses != nil && slices.Contains(p.Spec.Witnesses.Members, name) {
			return 1
		}
	}
	return 0
}

func trustsOf(p *policy.VaultPolicy, vault string) (found []*policy.Trust, err error) {
	trusts := map[string]bool{}
	if slices.Contains(p.Spec.Executors.Members, vault) {
		trusts[p.Spec.Executors.Trust] = true
	}
	for _, group := range p.Spec.Groups {
		if slices.Contains(group.Members, vault) && p.Spec.Vaults != "" {
			trusts[p.Spec.Vaults] = true
		}
	}
	if len(trusts) == 0 {
		return nil, fmt.Errorf("policy %s has no cloud vault %s", p.Name, vault)
	}
	for _, name := range slices.Sorted(maps.Keys(trusts)) {
		trust := p.FindTrust(name)
		if trust == nil {
			return nil, fmt.Errorf("policy %s has no trust %s", p.Name, name)
		}
		if trust.On() != policy.AWSNitro {
			return nil, fmt.Errorf("trust %s is for a vault on %s, and this makes only what one on %s needs: install a vault in a cluster with the chart", name, trust.On(), policy.AWSNitro)
		}
		if !slices.Contains(trust.Checks, policy.CheckWORM) {
			return nil, fmt.Errorf("trust %s does not check %s, so the policy does not say how long to keep the logs", name, policy.CheckWORM)
		}
		found = append(found, trust)
	}
	return found, nil
}

// and is a need that satisfies a trust as well.
func (n *Need) and(trust *policy.Trust) *Need {
	const day = 24 * time.Hour
	days := int((trust.Retention() + day - 1) / day)
	if n == nil {
		return &Need{Releases: slices.Clone(trust.Measurements), Days: days}
	}
	return &Need{Days: max(n.Days, days), Releases: slices.DeleteFunc(slices.Clone(n.Releases), func(m policy.Measurement) bool {
		return !slices.ContainsFunc(trust.Measurements, func(other policy.Measurement) bool { return maps.Equal(m.PCRs, other.PCRs) })
	})}
}
