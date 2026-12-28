package policy

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// GoogleKMS is how the address of a Google Cloud KMS key starts.
const GoogleKMS = "gcpkms://"

var googleKey = regexp.MustCompile(`^gcpkms://projects/[a-z0-9][a-z0-9.:-]*/locations/[a-z0-9-]+/keyRings/[a-zA-Z0-9_-]{1,63}/cryptoKeys/[a-zA-Z0-9_-]{1,63}/cryptoKeyVersions/[0-9]+$`)

// Reserve these files for GitHub Apps so a policy cannot select the broker's own signing key.
var mountedKey = regexp.MustCompile(`^GITHUB_APP_[A-Za-z0-9_-]+$`)

// IsMountedKey reports whether a broker may read this key from its secrets directory.
func IsMountedKey(name string) bool { return mountedKey.MatchString(name) }

// validateKeys checks a policy for an access broker. Nothing about
// shares, ledgers or what a vault proves would be kept, so none of it can be there.
func (p *VaultPolicy) validateKeys() error {
	var errs []error
	s := p.Spec
	if len(s.Groups) > 0 || len(s.Trust) > 0 || s.Witnesses != nil || s.Vaults != "" || len(s.Executors.Members) > 0 || s.Executors.Trust != "" || s.AcceptSingleProvider {
		errs = append(errs, errors.New("spec.keys is in place of groups, trust, witnesses, vaults, executors and acceptSingleProvider: leave them out"))
	}
	named := []string{}
	for _, key := range s.Keys {
		named = append(named, key.Secret)
		switch {
		case (key.KMS == "") == (key.MountedSecret == ""):
			errs = append(errs, fmt.Errorf("spec.keys: set exactly one of kms or mountedSecret for %q", key.Secret))
		case key.MountedSecret != "" && !IsMountedKey(key.MountedSecret):
			errs = append(errs, errors.New("spec.keys: mountedSecret must start with GITHUB_APP_ followed by letters, digits, underscores or hyphens"))
		case key.KMS != "" && !googleKey.MatchString(key.KMS):
			errs = append(errs, fmt.Errorf("spec.keys: %q is not a version of a Google Cloud KMS key", key.KMS))
		}
		if !p.Has(key.Secret) {
			errs = append(errs, fmt.Errorf("spec.keys has %q, which is not among spec.secrets", key.Secret))
		}
	}
	if name := repeated(named); name != "" {
		errs = append(errs, fmt.Errorf("spec.keys has %q twice", name))
	}
	for _, name := range s.Secrets {
		if !slices.Contains(named, name) {
			errs = append(errs, fmt.Errorf("spec.keys lacks %q", name))
		}
	}
	if len(s.Operations) != 1 || s.Operations[0].Kind != Issue {
		return errors.Join(append(errs, errors.New("spec.keys needs exactly one operation, of the kind issue"))...)
	}
	if s.Operations[0].Settle != "" {
		errs = append(errs, errors.New("settle needs a ledger, which spec.keys has none of"))
	}
	if g := s.Operations[0].GitHub; g != nil && g.API != "" {
		errs = append(errs, errors.New("github.api cannot be changed with spec.keys"))
	}
	return errors.Join(errs...)
}

// KeyOf returns the KMS address or mounted file name of a broker key.
func (p *VaultPolicy) KeyOf(secret string) (string, bool) {
	for _, key := range p.Spec.Keys {
		if key.Secret == secret {
			if key.MountedSecret != "" {
				return key.MountedSecret, true
			}
			return key.KMS, true
		}
	}
	return "", false
}

// GoogleKeyVersion is the resource name in the address of a Google Cloud KMS key.
func GoogleKeyVersion(address string) (string, bool) { return strings.CutPrefix(address, GoogleKMS) }
