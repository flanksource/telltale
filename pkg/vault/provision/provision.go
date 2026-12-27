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

// Need is what a policy asks of one of its cloud vaults.
type Need struct {
	// Releases may use the vault's key.
	Releases []policy.Measurement
	// Days is how long nobody can delete the logs.
	Days int
}

// Needs are those of a vault that a policy names. One that holds a share and also
// executes has to satisfy both trusts.
func Needs(p *policy.VaultPolicy, vault string) (*Need, error) {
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
	var need *Need
	for _, name := range slices.Sorted(maps.Keys(trusts)) {
		trust := p.FindTrust(name)
		if trust == nil {
			return nil, fmt.Errorf("policy %s has no trust %s", p.Name, name)
		}
		if !slices.Contains(trust.Checks, policy.CheckWORM) {
			return nil, fmt.Errorf("trust %s does not check %s, so the policy does not say how long to keep the logs", name, policy.CheckWORM)
		}
		const day = 24 * time.Hour
		days := int((trust.Retention() + day - 1) / day)
		if need == nil {
			need = &Need{Releases: slices.Clone(trust.Measurements), Days: days}
			continue
		}
		need.Days = max(need.Days, days)
		need.Releases = slices.DeleteFunc(need.Releases, func(m policy.Measurement) bool {
			return !slices.ContainsFunc(trust.Measurements, func(other policy.Measurement) bool { return maps.Equal(m.PCRs, other.PCRs) })
		})
	}
	if len(need.Releases) == 0 {
		return nil, errors.New("the trusts of the vault have no release in common")
	}
	return need, nil
}
