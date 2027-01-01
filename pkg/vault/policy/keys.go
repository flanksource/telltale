package policy

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/flanksource/commons-db/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

// GoogleKMS is how the address of a Google Cloud KMS key starts.
const GoogleKMS = "gcpkms://"

var googleKey = regexp.MustCompile(`^gcpkms://projects/[a-z0-9][a-z0-9.:-]*/locations/[a-z0-9-]+/keyRings/[a-zA-Z0-9_-]{1,63}/cryptoKeys/[a-zA-Z0-9_-]{1,63}/cryptoKeyVersions/[0-9]+$`)

// validateKeys checks a broker signing policy. Nothing about
// shares, ledgers or what a vault proves would be kept, so none of it can be there.
func (p *VaultPolicy) validateKeys() error {
	var errs []error
	s := p.Spec
	if len(s.Groups) > 0 || len(s.Trust) > 0 || s.Witnesses != nil || s.Vaults != "" || len(s.Executors.Members) > 0 || s.Executors.Trust != "" || s.AcceptSingleProvider || s.Threshold {
		errs = append(errs, errors.New("spec.keys is in place of groups, trust, witnesses, vaults, executors, acceptSingleProvider and threshold: leave them out"))
	}
	named := []string{}
	for _, key := range s.Keys {
		if strings.TrimSpace(key.Secret) == "" || strings.Contains(key.Secret, "PRIVATE KEY") {
			return errors.New("spec.keys.secret must name a secret, not contain a key")
		}
		named = append(named, key.Secret)
		switch {
		case (key.KMS != "") == (key.ValueFrom != nil):
			errs = append(errs, errors.New("spec.keys: choose exactly one of kms or valueFrom"))
		case key.ValueFrom != nil:
			ref := key.ValueFrom.SecretKeyRef
			if ref == nil || *key.ValueFrom != (types.EnvVarSource{SecretKeyRef: ref}) {
				errs = append(errs, errors.New("spec.keys.valueFrom supports only secretKeyRef"))
			} else if len(validation.IsDNS1123Subdomain(ref.Name)) != 0 || len(validation.IsConfigMapKey(ref.Key)) != 0 {
				errs = append(errs, errors.New("spec.keys.valueFrom.secretKeyRef requires a valid Secret name and data key"))
			}
		case !googleKey.MatchString(key.KMS):
			errs = append(errs, errors.New("spec.keys.kms is not a version of a Google Cloud KMS key"))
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

// KeyOf is the address of the key that a secret is, if a key service has it.
func (p *VaultPolicy) KeyOf(secret string) (string, bool) {
	key, found := p.SigningKey(secret)
	return key.KMS, found && key.KMS != ""
}

// SigningKey selects the source from this policy, without reading the key.
func (p *VaultPolicy) SigningKey(secret string) (Key, bool) {
	for _, key := range p.Spec.Keys {
		if key.Secret == secret {
			return key, true
		}
	}
	return Key{}, false
}

// GoogleKeyVersion is the resource name in the address of a Google Cloud KMS key.
func GoogleKeyVersion(address string) (string, bool) { return strings.CutPrefix(address, GoogleKMS) }
