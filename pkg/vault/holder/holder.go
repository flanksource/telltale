// Package holder decides whether a share may be released. Every holder decides
// for itself, from its own copy of the ledgers, and all by the same rules: cloud
// vaults, Macs and phones. An executor checks other vaults by them as well.
package holder

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/telltale/pkg/proxy/identity"
	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/operation/github"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// ErrWait is a refusal that time or an observation can change.
var ErrWait = errors.New("not yet")

func wait(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrWait}, args...)...)
}

const (
	// Longest is how long people have to agree to a request.
	Longest = time.Hour
	// evidence is how long the logs of a cloud may take to vouch for the time of a
	// request that settles. CloudTrail signs them once an hour.
	evidence = 2 * time.Hour
	clocks   = vault.Clocks
)

// Window is how long a request for an operation can stay open.
func Window(o *policy.Operation) time.Duration {
	if settling := o.Settling(); settling > 0 {
		return settling + evidence + Longest
	}
	return Longest
}

// Evidence is what a holder looks at besides the state: its own copies of the
// ledgers.
type Evidence interface {
	// Recorded is when the ledger says that it added an entry.
	Recorded(where vault.Where) (time.Time, error)
	// Witnessed is a time by which enough witnesses had seen it.
	Witnessed(ctx context.Context, where vault.Where, quorum ledger.Quorum) (time.Time, error)
	// Agrees checks heads that somebody else saw.
	Agrees(heads []ledger.Head) error
}

// Case is a request with everything that it depends on.
type Case struct {
	State    *vault.State
	Evidence Evidence
	Now      time.Time
	Roots    attest.Roots

	Request   *vault.Record[vault.Request]
	Envelope  *vault.Record[envelope.Envelope]
	Operation *policy.Operation
	// Quorum is the policy that the envelope was sealed for, whose holders and
	// executors decide. Policy is the one in force. They differ only while a
	// secret has to be split again.
	Quorum *vault.Policy
	Policy *vault.Policy
	// Recorded is when the request was there, by the ledger and the policy's
	// witnesses.
	Recorded time.Time
}

// Open finds a request, and checks it by the policy: what it is for, who asks,
// and that it is still open. With an error it gives the case too, if that is
// enough to record a refusal.
func Open(ctx context.Context, state *vault.State, evidence Evidence, network *vault.Network, id string, now time.Time) (*Case, error) {
	roots, err := network.Roots()
	if err != nil {
		return nil, err
	}
	c := &Case{State: state, Evidence: evidence, Now: now, Roots: roots, Request: state.Requests[id]}
	if c.Request == nil {
		return nil, fmt.Errorf("the ledger has no request %s", id)
	}
	for organization := range state.Fresh {
		if err := state.Current(organization, now); err != nil {
			return nil, wait("%w", err)
		}
	}
	r := c.Request.Body
	inForce := state.InForce[r.Secret]
	c.Envelope = state.Envelopes[r.Secret]
	if waiting := state.Waiting[r.Secret]; waiting != nil {
		return nil, wait("%s: %s has to be seen by its witnesses: %w", r.Secret, waiting, waiting.Reason)
	}
	if inForce == nil || c.Envelope == nil {
		return nil, fmt.Errorf("there is no secret %s", r.Secret)
	}
	c.Policy, c.Quorum = &inForce.Body, &state.Policies[c.Envelope.Body.Policy].Body
	if err := state.Witnessed(c.Policy, now); err != nil {
		return nil, wait("%w", err)
	}
	if digest, err := c.Policy.Policy.Digest(); err != nil || digest != r.Policy {
		return c, errors.New("the request is of a policy that is not in force")
	}
	if c.Envelope.ID != r.Envelope {
		return c, fmt.Errorf("the request is of another version of %s", r.Secret)
	}
	if c.Operation = c.Policy.Policy.FindOperation(r.Operation); c.Operation == nil {
		return c, fmt.Errorf("the policy has no operation %s", r.Operation)
	}
	if c.Operation.Kind != policy.Reshare && c.Envelope.Body.Policy != r.Policy {
		if c.Policy.Policy.Spec.Threshold || c.Envelope.Body.Signs() {
			return c, fmt.Errorf("%s is still split for an older policy: put it in again, since shares that sign can't be split anew", r.Secret)
		}
		return c, fmt.Errorf("%s is still split for an older policy: reshare it first", r.Secret)
	}
	if err := c.authorize(); err != nil {
		return c, err
	}
	return c, c.time(ctx)
}

func (c *Case) authorize() error {
	r := c.Request
	organization, name, _ := strings.Cut(r.By, "/")
	if !slices.Contains(c.Policy.Policy.Spec.Organizations, organization) {
		return fmt.Errorf("%s does not take part in the policy", organization)
	}
	member := c.State.Members[r.By]
	if member != nil && member.Suspended != "" {
		return fmt.Errorf("%s is suspended: %s", r.By, member.Suspended)
	}
	if member == nil && !c.State.Admin(r.By) {
		return fmt.Errorf("%s is neither a member nor an administrator any more", r.By)
	}
	if c.Operation.Kind == policy.Reshare {
		if !c.State.Admin(r.By) {
			return fmt.Errorf("only an administrator can ask to reshare, and %s is none", r.By)
		}
		return nil
	}
	claims := jwt.MapClaims{}
	if member != nil {
		claims["role"], claims["person"] = string(member.Role), member.Person
	}
	_, err := c.Operation.Authorize(&identity.Caller{Provider: organization, Subject: name, Claims: claims}, r.Body.Secret, r.Body.Input)
	return err
}

// time checks that the request is recorded, still open, and settled.
func (c *Case) time(ctx context.Context) error {
	r := c.Request
	if c.State.Uses[r.ID] != nil {
		return errors.New("the request was used already")
	}
	var err error
	if c.Recorded, err = c.Evidence.Recorded(r.Where); err != nil {
		return err
	}
	if !c.Now.Before(r.Body.Expires) {
		return errors.New("the request is over")
	}
	if r.Body.Expires.After(r.At.Add(Window(c.Operation))) {
		return fmt.Errorf("the request stays open for longer than %s", Window(c.Operation))
	}
	if late := c.Recorded.Sub(r.At); late < -clocks || late > clocks {
		return errors.New("the request was not recorded when it says")
	}
	if quorum, needed := c.State.Quorum(c.Policy, r.Where.Organization, false); needed {
		seen, err := c.Evidence.Witnessed(ctx, r.Where, quorum)
		if err != nil {
			return wait("the witnesses of the policy have not seen the request: %w", err)
		}
		if seen.After(c.Recorded) {
			c.Recorded = seen
		}
	}
	if settled := c.Recorded.Add(c.Operation.Settling()); c.Now.Before(settled) {
		return wait("the request settles at %s", settled.UTC().Format(time.RFC3339))
	}
	return nil
}

// Executor checks who will act: that it may, that it proved what it runs for
// this request alone, and that observers vouch for it.
func (c *Case) Executor(ctx context.Context, offer *vault.Record[vault.Offer]) error {
	r := c.Request
	if offer == nil || offer.Body.Request != r.ID || offer.By != r.Body.Executor {
		return errors.New("the offer is not for this request")
	}
	organization, name, _ := strings.Cut(offer.By, "/")
	if !slices.Contains(c.Quorum.Policy.Spec.Executors.Members, name) {
		return fmt.Errorf("%s is no executor of the policy", offer.By)
	}
	member := c.State.Holder(c.Quorum, name)
	if member == nil || member.Organization != organization {
		return fmt.Errorf("%s is not as it was when the policy was signed", offer.By)
	}
	trust := c.Quorum.Policy.FindTrust(c.Quorum.Policy.Spec.Executors.Trust)
	if err := meant(member, trust); err != nil {
		return err
	}
	prove := c.machine
	if trust.On() == policy.Kubernetes {
		prove = c.pod
	}
	instance, err := prove(offer, member, trust)
	if err != nil {
		return err
	}
	return c.Trusted(ctx, member, trust, instance)
}

// meant checks that a trust is for what a vault runs on, so that no evidence of one
// platform is ever looked at for the other.
func meant(member *vault.Enrolled, trust *policy.Trust) error {
	if member.On() != trust.On() {
		return fmt.Errorf("%s runs on %s, and trust %s is for %s", member.ID(), member.On(), trust.Name, trust.On())
	}
	return nil
}

// window is when the evidence of an offer must have been made.
func (c *Case) window() attest.Window {
	return attest.Window{From: c.Recorded.Add(-clocks), To: c.Now.Add(time.Minute)}
}

// machine checks what the hypervisor signed for an offer, and gives its instance.
func (c *Case) machine(offer *vault.Record[vault.Offer], member *vault.Enrolled, trust *policy.Trust) (string, error) {
	document, err := attest.Nitro(offer.Body.Document, c.Roots.Nitro, c.window())
	if err != nil {
		return "", fmt.Errorf("the offer of %s: %w", offer.By, err)
	}
	if string(document.UserData) != string(vault.OfferData(c.Request.ID, offer.Body.Key, member.SignKey)) {
		return "", fmt.Errorf("the document of %s is not for this offer", offer.By)
	}
	if !slices.ContainsFunc(trust.Measurements, func(m policy.Measurement) bool { return document.Matches(m.PCRs) }) {
		return "", fmt.Errorf("%s does not run a release that the policy accepts", offer.By)
	}
	return document.Instance(), nil
}

// pod checks what a cluster signed for an offer, and gives the pod's UID. That says
// nothing of what the pod runs, which only observations of this very pod do.
func (c *Case) pod(offer *vault.Record[vault.Offer], member *vault.Enrolled, _ *policy.Trust) (string, error) {
	pod, err := member.Kubernetes.Pod(offer.Body.Document, vault.OfferData(c.Request.ID, offer.Body.Key, member.SignKey), c.window())
	if err != nil {
		return "", fmt.Errorf("the offer of %s: %w", offer.By, err)
	}
	return pod.UID, nil
}

// Vault checks a cloud vault that holds a share.
func (c *Case) Vault(ctx context.Context, member *vault.Enrolled) error {
	return c.Trusted(ctx, member, c.Quorum.Policy.FindTrust(c.Quorum.Policy.Spec.Vaults), "")
}

// Trusted checks that nobody suspended a vault, that none of its canaries were
// used, and that enough observers saw it to be as the policy says.
func (c *Case) Trusted(ctx context.Context, member *vault.Enrolled, trust *policy.Trust, instance string) error {
	if err := meant(member, trust); err != nil {
		return err
	}
	if member.Suspended != "" {
		return fmt.Errorf("%s is suspended: %s", member.ID(), member.Suspended)
	}
	for _, trip := range c.State.Trips {
		if trip.Body.Vault == member.ID() {
			return fmt.Errorf("a canary of %s was used: %s", member.ID(), trip.Body.Canary)
		}
	}
	digest := c.Envelope.Body.Policy
	latest := map[string]*vault.Record[vault.Observation]{}
	for _, o := range c.State.Observations {
		observer, _, _ := strings.Cut(o.By, "/")
		if o.Body.Vault != member.ID() || o.Body.Policy != digest || o.Body.Trust != trust.Name || !slices.Contains(c.Quorum.Policy.Spec.Organizations, observer) {
			continue
		}
		if last := latest[o.By]; last == nil || o.At.After(last.At) {
			latest[o.By] = o
		}
	}
	good, independent, problems := 0, 0, []string{}
	for by, o := range latest {
		if err := c.observation(ctx, o, member, trust, instance); err != nil {
			problems = append(problems, by+": "+err.Error())
			continue
		}
		good++
		if !strings.HasPrefix(by, member.Organization+"/") {
			independent++
		}
	}
	if good < trust.Observers.Need || independent < trust.Observers.Independent {
		slices.Sort(problems)
		return wait("%s has %d of %d observations, %d of %d independent: %s", member.ID(), good, trust.Observers.Need, independent, trust.Observers.Independent, strings.Join(problems, "; "))
	}
	return nil
}

func (c *Case) observation(ctx context.Context, o *vault.Record[vault.Observation], member *vault.Enrolled, trust *policy.Trust, instance string) error {
	if by := c.State.Members[o.By]; by == nil || by.Suspended != "" {
		return errors.New("the observer is suspended")
	}
	if o.Body.Member != member.Digest {
		return errors.New("it is of the vault before it was enrolled again")
	}
	for _, check := range trust.Checks {
		if problem, made := o.Body.Checks[check]; !made {
			return fmt.Errorf("it has no check %s", check)
		} else if problem != "" {
			return fmt.Errorf("%s: %s", check, problem)
		}
	}
	if trust.On() == policy.Kubernetes {
		if err := o.Body.Reported.Accepted(trust); err != nil {
			return err
		}
	}
	if age := c.Now.Sub(o.At); age > trust.Age() || age < -clocks {
		return fmt.Errorf("it is of %s, and may be %s old", o.At.Format(time.RFC3339), trust.MaxAge)
	}
	recorded, err := c.Evidence.Recorded(o.Where)
	if err != nil {
		return err
	}
	if late := recorded.Sub(o.At); late < -clocks || late > clocks {
		return errors.New("it was not recorded when it says")
	}
	if instance != "" && o.Body.Instance != instance {
		if trust.On() == policy.Kubernetes {
			return fmt.Errorf("it is of pod %s, not %s", o.Body.Instance, instance)
		}
		return fmt.Errorf("it is of instance %s, not %s", o.Body.Instance, instance)
	}
	// Only a log that shows everything up to the request says that nobody
	// prepared for it.
	if c.Operation.Settling() > 0 && o.Body.Covers.Before(c.Recorded) {
		return fmt.Errorf("the vault's log is known only until %s, before the request", o.Body.Covers.Format(time.RFC3339))
	}
	return c.Evidence.Agrees(o.Body.Heads)
}

// Release checks everything, and then opens this holder's share for one offer. With
// threshold the share stays here, and what it signed goes to the executor.
func (c *Case) Release(ctx context.Context, self string, key ecdh.KeyExchanger, offerID string) (*envelope.Released, error) {
	if err := c.May(ctx, self, offerID); err != nil {
		return nil, err
	}
	_, name, _ := strings.Cut(self, "/")
	executor := c.State.Offers[offerID].Body.Key
	if !c.Quorum.Policy.Spec.Threshold {
		return c.Envelope.Body.Release(name, key, executor, []byte(offerID))
	}
	notes, err := c.notes()
	if err != nil {
		return nil, err
	}
	digests := make([][sha256.Size]byte, len(notes))
	for i, note := range notes {
		digests[i] = note.Digest()
	}
	return c.Envelope.Body.Sign(name, key, executor, []byte(offerID), digests)
}

// notes are what a holder signs with threshold. It makes them itself, by the policy, so
// nobody can have it sign anything else. Others may agree much later, and GitHub takes a
// note for minutes only, so there is one for each time until the request is over.
func (c *Case) notes() ([]github.Note, error) {
	if c.Operation.Kind != policy.Issue || c.Operation.GitHub == nil {
		return nil, fmt.Errorf("operation %s is none that holders can sign for", c.Operation.Name)
	}
	return github.Notes(*c.Operation.GitHub, c.Now, c.Request.Body.Expires)
}

// May is everything that a holder checks before it uses its key.
func (c *Case) May(ctx context.Context, self, offerID string) error {
	if c.Request.By == self {
		return errors.New("nobody approves their own request")
	}
	organization, name, _ := strings.Cut(self, "/")
	member := c.State.Holder(c.Quorum, name)
	if member == nil || member.Organization != organization {
		return fmt.Errorf("%s is not as it was when the policy was signed", self)
	}
	if member.Suspended != "" {
		return fmt.Errorf("%s is suspended: %s", self, member.Suspended)
	}
	if err := c.Executor(ctx, c.State.Offers[offerID]); err != nil {
		return err
	}
	if member.Role == vault.RoleVault {
		return c.Vault(ctx, member)
	}
	return nil
}
