package policy

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	cedargo "github.com/cedar-policy/cedar-go"

	"github.com/flanksource/telltale/pkg/proxy/cedar"
	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/proxy/principal"
	"github.com/flanksource/telltale/pkg/vault/threshold"
)

// Party is what a policy has to know of an enrolled holder or vault.
type Party struct {
	Organization string
	// Provider is the cloud that a vault is in, or kubernetes for a pod, whatever its
	// cluster: nothing proves that two are run by different people. A device has none.
	Provider string
	// Person is whose device it is. A vault has none.
	Person string
	// Unattested is a device without Apple's evidence of what holds its keys.
	Unattested bool
}

// Validate checks the policy on its own.
func (p *VaultPolicy) Validate() error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if p.Name == "" {
		fail("metadata.name is required")
	}
	if p.Spec.Revision < 1 {
		fail("spec.revision starts at 1")
	}
	lists := map[string][]string{"organizations": p.Spec.Organizations, "secrets": p.Spec.Secrets}
	if len(p.Spec.Keys) == 0 {
		lists["executors.members"] = p.Spec.Executors.Members
	}
	for field, names := range lists {
		if len(names) == 0 {
			fail("spec.%s is empty", field)
		}
		if name := repeated(names); name != "" {
			fail("spec.%s has %q twice", field, name)
		}
	}
	if len(p.Spec.Keys) > 0 {
		errs = append(errs, p.validateKeys())
	} else {
		errs = append(errs, p.validateGroups(), p.validateTrust(), p.validateSettling(), p.validateWitnesses(), p.validateThreshold())
	}
	if len(p.Spec.Operations) == 0 {
		fail("spec.operations is empty")
	}
	// A signature can be the very one that a token is issued for, so whoever may
	// sign could have any token.
	signs := func(o Operation) bool { return o.Kind.Signs() }
	issues := func(o Operation) bool { return o.Kind == Issue }
	if slices.ContainsFunc(p.Spec.Operations, signs) && slices.ContainsFunc(p.Spec.Operations, issues) {
		fail("spec.operations has both sign and issue: a key that signs anything can also make tokens without their limits, so give each a secret and a policy of its own")
	}
	names := map[string]bool{}
	for i := range p.Spec.Operations {
		o := &p.Spec.Operations[i]
		if names[o.Name] || o.Name == "" {
			fail("operation %q needs a name of its own", o.Name)
		}
		names[o.Name] = true
		if err := o.validate(); err != nil {
			fail("operation %s: %w", o.Name, err)
		}
	}
	return errors.Join(errs...)
}

func repeated(names []string) string {
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] || name == "" {
			return name
		}
		seen[name] = true
	}
	return ""
}

func (p *VaultPolicy) validateGroups() error {
	if len(p.Spec.Groups) == 0 {
		return errors.New("spec.groups is empty")
	}
	var errs []error
	names, members := map[string]bool{}, map[string]string{}
	for _, g := range p.Spec.Groups {
		if names[g.Name] || g.Name == "" {
			errs = append(errs, fmt.Errorf("group %q needs a name of its own", g.Name))
		}
		names[g.Name] = true
		if g.Need < 1 || g.Need > len(g.Members) {
			errs = append(errs, fmt.Errorf("group %s needs %d of %d members", g.Name, g.Need, len(g.Members)))
		}
		for _, member := range g.Members {
			if other, there := members[member]; there {
				errs = append(errs, fmt.Errorf("%s is in group %s and in %s: one share cannot count twice", member, other, g.Name))
			}
			members[member] = g.Name
		}
	}
	return errors.Join(errs...)
}

// validateThreshold refuses what shares that only sign can't do. Holders have to know
// what they sign, and only for issue do they make it themselves.
func (p *VaultPolicy) validateThreshold() error {
	if !p.Spec.Threshold {
		return nil
	}
	var errs []error
	for _, o := range p.Spec.Operations {
		switch o.Kind {
		case Issue:
		case Reshare:
			errs = append(errs, fmt.Errorf("operation %s: with threshold nobody has the secret to split it again: leave reshare out, and put a new key in", o.Name))
		default:
			errs = append(errs, fmt.Errorf("operation %s: threshold is only for the kind %s, and not for %s", o.Name, Issue, o.Kind))
		}
	}
	if len(p.Spec.Groups) != 1 {
		errs = append(errs, fmt.Errorf("with threshold there is one group, and not %d: the key is split so that any of its members can sign, as many as it needs", len(p.Spec.Groups)))
	}
	for _, g := range p.Spec.Groups {
		if err := (threshold.Quorum{Need: g.Need, Members: len(g.Members)}).Check(); err != nil {
			errs = append(errs, fmt.Errorf("group %s with threshold: %w", g.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (p *VaultPolicy) validateWitnesses() error {
	w := p.Spec.Witnesses
	if w == nil {
		return nil
	}
	if len(w.Members) == 0 || w.Need < 1 {
		return fmt.Errorf("spec.witnesses needs %d of %d members: leave it out to need none", w.Need, len(w.Members))
	}
	if name := repeated(w.Members); name != "" {
		return fmt.Errorf("spec.witnesses has %q twice", name)
	}
	return nil
}

// validateWitnessParties checks that the witnesses are vaults, and that none of the
// ledgers can show two versions: any two groups of more than half have a witness in
// common, and it is not one that whoever runs the ledger has the key of.
func (p *VaultPolicy) validateWitnessParties(parties map[string]Party) error {
	w := p.Spec.Witnesses
	if w == nil {
		return nil
	}
	for _, name := range w.Members {
		if parties[name].Provider == "" {
			return fmt.Errorf("%s is a device, and only a cloud vault can be a witness", name)
		}
		// It could run beside the ledger, where one administrator has the keys of both.
		if parties[name].Provider == string(Kubernetes) {
			return fmt.Errorf("%s runs on kubernetes, so it can't be a witness: whoever administers its cluster could sign two versions of a ledger", name)
		}
	}
	var errs []error
	for _, organization := range p.Spec.Organizations {
		count := 0
		for _, name := range w.Members {
			if p.Witnesses(parties[name].Organization, organization) {
				count++
			}
		}
		if least := count/2 + 1; w.Need < least || w.Need > count {
			errs = append(errs, fmt.Errorf("spec.witnesses needs %d for the ledger of %s, and has %d that count for it: it has to be more than half of them, so that no ledger can show two versions", w.Need, organization, count))
		}
	}
	return errors.Join(errs...)
}

// Witnesses reports whether a vault of one organization counts as a witness of
// another's ledger. Its own count only where nobody else takes part.
func (p *VaultPolicy) Witnesses(vault, ledger string) bool {
	return vault != ledger || len(p.Spec.Organizations) == 1
}

func (p *VaultPolicy) validateTrust() error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	for field, name := range map[string]string{"vaults": p.Spec.Vaults, "executors.trust": p.Spec.Executors.Trust} {
		if name == "" && field == "vaults" {
			continue
		}
		if p.FindTrust(name) == nil {
			fail("spec.%s is %q, which spec.trust does not have", field, name)
		}
	}
	for i := range p.Spec.Trust {
		t := &p.Spec.Trust[i]
		errs = append(errs, t.validatePlatform())
		for _, check := range t.Checks {
			if !slices.Contains(Checks, check) {
				fail("trust %s: there is no check %q: use one of %s", t.Name, check, strings.Join(Checks, ", "))
			}
		}
		// Who a vault is and what it runs is what every other check rests on.
		for _, check := range []string{CheckIdentity, CheckMeasurements} {
			if !slices.Contains(t.Checks, check) {
				fail("trust %s needs the check %s, which the others rest on", t.Name, check)
			}
		}
		if err := positive(t.MaxAge); err != nil {
			fail("trust %s: maxAge: %w", t.Name, err)
		}
		if slices.Contains(t.Checks, CheckWORM) {
			if err := positive(t.MinRetention); err != nil {
				fail("trust %s: minRetention: %w", t.Name, err)
			}
		}
		if len(t.Measurements) == 0 {
			fail("trust %s accepts no measurements", t.Name)
		}
		for _, m := range t.Measurements {
			if err := m.validate(t.On()); err != nil {
				fail("trust %s: release %s: %w", t.Name, m.Release, err)
			}
		}
		if t.Observers.Need < 1 || t.Observers.Independent < 0 || t.Observers.Independent > t.Observers.Need {
			fail("trust %s needs %d observers and %d independent ones", t.Name, t.Observers.Need, t.Observers.Independent)
		}
		if t.Observers.Independent > 0 && len(p.Spec.Organizations) < 2 {
			fail("trust %s needs an independent observer, and there is one organization", t.Name)
		}
		if t.Observers.Independent == 0 && len(p.Spec.Organizations) > 1 {
			fail("trust %s needs no independent observer, so an organization could vouch for itself", t.Name)
		}
	}
	return errors.Join(errs...)
}

// validatePlatform refuses what nobody could ever prove of the platform.
func (t *Trust) validatePlatform() error {
	switch t.On() {
	case AWSNitro:
		return nil
	case Kubernetes:
	default:
		return fmt.Errorf("trust %s: there is no platform %q: use %s or %s", t.Name, t.Platform, AWSNitro, Kubernetes)
	}
	var errs []error
	for _, check := range t.Checks {
		if slices.Contains(Checks, check) && !slices.Contains(InCluster, check) {
			errs = append(errs, fmt.Errorf("trust %s: a cluster can't prove %s: on %s the checks are %s", t.Name, check, Kubernetes, strings.Join(InCluster, " and ")))
		}
	}
	if t.MinRetention != "" {
		errs = append(errs, fmt.Errorf("trust %s: a cluster can't prove how long logs are kept: leave out minRetention", t.Name))
	}
	return errors.Join(errs...)
}

// validateSettling refuses to wait for logs that would never vouch for the time
// before a request.
func (p *VaultPolicy) validateSettling() error {
	var errs []error
	for _, name := range []string{p.Spec.Vaults, p.Spec.Executors.Trust} {
		trust := p.FindTrust(name)
		if trust == nil || trust.On() != Kubernetes {
			continue
		}
		for i := range p.Spec.Operations {
			if o := &p.Spec.Operations[i]; o.Settling() > 0 {
				errs = append(errs, fmt.Errorf("operation %s: settle needs logs that show the time before a request, which a cluster can't prove for trust %s: leave it out", o.Name, name))
			}
		}
	}
	return errors.Join(errs...)
}

var imageDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (m Measurement) validate(platform Platform) error {
	if platform == Kubernetes {
		if len(m.PCRs) > 0 {
			return errors.New("a release for kubernetes names an image and no PCRs, which only a machine has")
		}
		if !imageDigest.MatchString(m.Image) {
			return fmt.Errorf("the image %q is not sha256: and 64 hexadecimal digits: a tag could become another image", m.Image)
		}
		return nil
	}
	if m.Image != "" {
		return errors.New("a release for aws-nitro names PCRs and no image, which AWS does not measure")
	}
	// PCR4 is the boot code of an EC2 instance, PCR7 its Secure Boot policy, and
	// PCR0 the image of an enclave.
	if m.PCRs["0"] == "" && m.PCRs["4"] == "" && m.PCRs["7"] == "" {
		return errors.New("it says nothing of what runs: give PCR 4 and 12, or 7, or an enclave's 0")
	}
	if m.PCRs["4"] != "" && m.PCRs["12"] == "" {
		return errors.New("PCR 4 needs PCR 12, or the boot command line could be changed")
	}
	for index, value := range m.PCRs {
		if raw, err := hex.DecodeString(value); err != nil || len(raw) != 48 {
			return fmt.Errorf("PCR %s is not 48 bytes in hexadecimal", index)
		}
		// Debug enclaves have only zeros, and so has a register that nothing used.
		if strings.Trim(value, "0") == "" {
			return fmt.Errorf("PCR %s is all zeros, as when debugging", index)
		}
	}
	return nil
}

func positive(value string) error {
	if d, err := time.ParseDuration(value); err != nil {
		return err
	} else if d <= 0 {
		return fmt.Errorf("%s is not positive", value)
	}
	return nil
}

func (o *Operation) validate() error {
	var errs []error
	if o.Settle != "" {
		if d, err := time.ParseDuration(o.Settle); err != nil || d < 0 {
			errs = append(errs, fmt.Errorf("settle %q is not a duration", o.Settle))
		}
	}
	if (o.GitHub != nil) != (o.Kind == Issue) {
		errs = append(errs, errors.New("github is for the kind issue, which needs it"))
	}
	if (o.HTTP != nil) != (o.Kind == Call) {
		errs = append(errs, errors.New("http is for the kind call, which needs it"))
	}
	switch o.Kind {
	case Sign, SignBatch:
	case Issue:
		if o.GitHub != nil {
			errs = append(errs, o.GitHub.Validate())
		}
	case Call:
		if o.HTTP != nil {
			errs = append(errs, o.HTTP.Validate())
		}
	case Reshare:
		if o.Policy != "" {
			errs = append(errs, errors.New("a reshare is for administrators alone, and takes no policy"))
		}
		return errors.Join(errs...)
	default:
		return fmt.Errorf("there is no kind %q", o.Kind)
	}
	return errors.Join(append(errs, o.validateRules())...)
}

// Validate checks an app's settings.
func (g *GitHub) Validate() error {
	if g.API != "" && !isHTTPS(g.API) {
		return fmt.Errorf("github.api %q is not an https URL", g.API)
	}
	if g.AppID == "" || g.InstallationID == "" || len(g.Permissions) == 0 {
		return errors.New("github needs an appId, an installationId and permissions")
	}
	return nil
}

// Validate checks where a secret can be sent.
func (h *HTTP) Validate() error {
	if !isHTTPS(h.URL) || h.Header == "" {
		return errors.New("http needs an https url and a header")
	}
	return nil
}

func isHTTPS(value string) bool {
	u, err := url.Parse(value)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

// Action is the Cedar action of an operation.
func (o *Operation) Action() string { return "vault:" + o.Name }

func (o *Operation) validateRules() error {
	if strings.TrimSpace(o.Policy) == "" {
		return errors.New("without a policy nobody could ask for it")
	}
	rules, err := cedar.Load("policy", []byte(o.Policy))
	if err != nil {
		return err
	}
	scopes, err := rules.Scopes()
	if err != nil {
		return err
	}
	permits := false
	for _, scope := range scopes {
		permits = permits || scope.Permit
		for _, action := range scope.Actions {
			if action != o.Action() {
				return fmt.Errorf("@id %q is for action %q, which never happens here: it is %q", scope.ID, action, o.Action())
			}
		}
	}
	if !permits {
		return errors.New("no rule permits anything")
	}
	return nil
}

// Authorize has the operation's rules decide on a request, and gives the ids of
// those that did. Input's strings are the context.
func (o *Operation) Authorize(caller *identity.Caller, secret string, input map[string]any) ([]string, error) {
	if err := o.Kind.validateInput(input); err != nil {
		return nil, err
	}
	rules, err := cedar.Load("policy", []byte(o.Policy))
	if err != nil {
		return nil, err
	}
	context := cedargo.RecordMap{}
	for name, value := range input {
		if text, ok := value.(string); ok {
			context[cedargo.String(name)] = cedargo.String(text)
		}
	}
	who, entities := principal.Of(caller)
	decision := rules.Decide(entities, cedargo.Request{
		Principal: who, Action: cedargo.NewEntityUID("Action", cedargo.String(o.Action())),
		Resource: cedargo.NewEntityUID("Secret", cedargo.String(secret)), Context: cedargo.NewRecord(context),
	})
	switch {
	case !decision.Allow && len(decision.Rules) == 0:
		return nil, fmt.Errorf("no rule of operation %s permits it", o.Name)
	case !decision.Allow:
		return nil, fmt.Errorf("operation %s: refused by %s", o.Name, strings.Join(decision.Rules, ", "))
	}
	return decision.Rules, nil
}

// ValidateParties checks who the members are: that no one organization, cloud
// provider or person could use the secret without another.
func (p *VaultPolicy) ValidateParties(find func(name string) (Party, bool)) error {
	if len(p.Spec.Keys) > 0 {
		return errors.New("spec.keys is for an access broker: vaults use secrets that several hold shares of")
	}
	parties := map[string]Party{}
	for _, name := range p.Members() {
		party, found := find(name)
		if !found {
			return fmt.Errorf("%s is not enrolled", name)
		}
		if !slices.Contains(p.Spec.Organizations, party.Organization) {
			return fmt.Errorf("%s is of %s, which does not take part", name, party.Organization)
		}
		parties[name] = party
	}
	for _, name := range p.Spec.Executors.Members {
		if parties[name].Provider == "" {
			return fmt.Errorf("%s is a device, and only a cloud vault can be an executor", name)
		}
	}
	errs := []error{p.validatePlatforms(parties)}
	for _, name := range p.holders() {
		if p.Spec.RequireAttestedDevices && parties[name].Unattested {
			errs = append(errs, fmt.Errorf("%s has no proof from Apple that its keys are in the genuine app, which spec.requireAttestedDevices needs", name))
		}
	}
	if len(p.Spec.Organizations) > 1 {
		if name := p.alone(p.Spec.Groups, parties, func(party Party) string { return party.Organization }); name != "" {
			errs = append(errs, fmt.Errorf("organization %s could satisfy every group alone", name))
		}
	}
	errs = append(errs, p.validatePeople(parties), p.validateProviders(parties), p.validateWitnessParties(parties))
	if p.Spec.Vaults == "" && slices.ContainsFunc(p.holders(), func(name string) bool { return parties[name].Provider != "" }) {
		errs = append(errs, errors.New("spec.vaults is required, since a cloud vault holds a share"))
	}
	return errors.Join(errs...)
}

// validatePlatforms checks that each vault runs on what its trust is for. What one
// platform says could never meet a trust for the other.
func (p *VaultPolicy) validatePlatforms(parties map[string]Party) error {
	var errs []error
	check := func(names []string, trust *Trust) {
		for _, name := range names {
			provider := parties[name].Provider
			if trust != nil && provider != "" && (provider == string(Kubernetes)) != (trust.On() == Kubernetes) {
				errs = append(errs, fmt.Errorf("%s runs on %s, and trust %s is for %s", name, provider, trust.Name, trust.On()))
			}
		}
	}
	check(p.Spec.Executors.Members, p.FindTrust(p.Spec.Executors.Trust))
	check(p.holders(), p.FindTrust(p.Spec.Vaults))
	return errors.Join(errs...)
}

// validatePeople checks that no one person could agree in place of several. The
// devices of a person count once.
func (p *VaultPolicy) validatePeople(parties map[string]Party) error {
	person := func(party Party) string { return party.Person }
	var errs []error
	if name := p.alone(p.Spec.Groups, parties, person); name != "" {
		errs = append(errs, fmt.Errorf("%s could satisfy every group alone, with several devices", name))
	}
	for _, g := range p.Spec.Groups {
		if name := p.alone([]Group{g}, parties, person); name != "" && g.Need > 1 {
			errs = append(errs, fmt.Errorf("%s could satisfy group %s alone, with several devices", name, g.Name))
		}
		others := map[string]bool{}
		for _, member := range g.Members {
			if who := parties[member].Person; who != "" {
				others["person "+who] = true
			} else {
				others["vault "+member] = true
			}
		}
		if len(others) < g.Need {
			errs = append(errs, fmt.Errorf("group %s needs %d, and its devices are of %d people", g.Name, g.Need, len(others)))
		}
	}
	return errors.Join(errs...)
}

// validateProviders checks that no cloud provider could act alone, and that
// having all vaults with one is on purpose.
func (p *VaultPolicy) validateProviders(parties map[string]Party) error {
	provider := func(party Party) string { return party.Provider }
	if name := p.alone(p.Spec.Groups, parties, provider); name != "" {
		return fmt.Errorf("provider %s could satisfy every group alone: add a group of devices", name)
	}
	if p.Spec.AcceptSingleProvider {
		return nil
	}
	var clouds []Group
	providers := map[string]bool{}
	for _, g := range p.Spec.Groups {
		if !slices.ContainsFunc(g.Members, func(name string) bool { return parties[name].Provider == "" }) {
			clouds = append(clouds, g)
		}
		for _, name := range g.Members {
			if in := parties[name].Provider; in != "" {
				providers[in] = true
			}
		}
	}
	if name := p.alone(clouds, parties, provider); name != "" {
		return fmt.Errorf("provider %s could satisfy every group of vaults alone: set acceptSingleProvider to accept that", name)
	}
	if len(providers) == 1 {
		return errors.New("every vault is with one provider: set acceptSingleProvider to accept that")
	}
	return nil
}

func (p *VaultPolicy) holders() (names []string) {
	for _, g := range p.Spec.Groups {
		names = append(names, g.Members...)
	}
	return names
}

// alone finds a side that has enough members in each of groups.
func (p *VaultPolicy) alone(groups []Group, parties map[string]Party, side func(Party) string) string {
	if len(groups) == 0 {
		return ""
	}
	satisfied := map[string]int{}
	for _, g := range groups {
		counts := map[string]int{}
		for _, name := range g.Members {
			if s := side(parties[name]); s != "" {
				counts[s]++
			}
		}
		for s, count := range counts {
			if count >= g.Need {
				satisfied[s]++
			}
		}
	}
	var names []string
	for s, count := range satisfied {
		if count == len(groups) {
			names = append(names, s)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}
