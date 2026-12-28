// Package observe checks a cloud vault from outside. The vault is taken for a
// possible liar: what to look at comes from its enrolment, the answers come
// from AWS itself, and an answer that AWS refuses is a failed check. For a vault in
// a pod they come from its cluster, whose administrator could lie as well.
package observe

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/cluster"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

const credentialsInfo = "telltale vault credentials v1"

// Delivery is the usual Observer.Delivery. AWS says that CloudTrail typically
// writes a call to a log file within 5 minutes, and promises no time.
const Delivery = 15 * time.Minute

// Observer checks vaults, and states what it saw.
type Observer struct {
	Node *vault.Node
	HTTP *http.Client
	// ProbeWait is how long it waits for its own canary read to be logged.
	ProbeWait time.Duration
	// Delivery is how late a call may come to the log files. An observation
	// covers the time until this long before the end of the last digest. It is an
	// allowance: a call that comes later still is seen, but only after that.
	Delivery time.Duration
	// Directory keeps how far each vault's log was read, and what was in it.
	Directory string
	// Clusters are where this observer may read the pods of vaults, by the vault's
	// organization/name.
	Clusters map[string]cluster.API

	mu     sync.Mutex
	probes map[string]map[string]time.Time
	tokens map[string]*attest.Tokens
}

// target is a vault that is being looked at.
type target struct {
	state    *vault.State
	member   *vault.Enrolled
	trust    *policy.Trust
	config   aws.Config
	document *attest.Document
	history  *history
	// first is when the vault was enrolled at first. Canaries count from then.
	first time.Time
	// seen is until when the state has everything, and delivery that of the
	// observer.
	seen     time.Time
	delivery time.Duration
	covers   time.Time
	trips    []vault.Trip
}

// Task is a vault to look at, for one trust of a policy.
type Task struct{ Vault, Policy, Trust string }

// Tasks are what the policies need observations of.
func Tasks(state *vault.State) (tasks []Task) {
	for _, e := range state.Envelopes {
		tasks = append(tasks, tasksOf(state, e.Body.Policy)...)
	}
	for _, p := range state.InForce {
		if digest, err := p.Body.Policy.Digest(); err == nil {
			tasks = append(tasks, tasksOf(state, digest)...)
		}
	}
	slices.SortFunc(tasks, func(a, b Task) int {
		return strings.Compare(a.Vault+a.Policy+a.Trust, b.Vault+b.Policy+b.Trust)
	})
	return slices.Compact(tasks)
}

func tasksOf(state *vault.State, digest string) (tasks []Task) {
	body := &state.Policies[digest].Body
	add := func(names []string, trust string) {
		for _, name := range names {
			if member := state.Holder(body, name); member != nil && member.Role == vault.RoleVault {
				tasks = append(tasks, Task{Vault: member.ID(), Policy: digest, Trust: trust})
			}
		}
	}
	add(body.Policy.Spec.Executors.Members, body.Policy.Spec.Executors.Trust)
	for _, g := range body.Policy.Spec.Groups {
		add(g.Members, body.Policy.Spec.Vaults)
	}
	return tasks
}

// Observe looks at a vault, and records what it saw and which canaries were
// used. The error is of recording. What is wrong with the vault is in the
// observation.
func (o *Observer) Observe(ctx context.Context, state *vault.State, task Task) (*vault.Observation, error) {
	recorded := state.Policies[task.Policy]
	member := state.Members[task.Vault]
	if recorded == nil || member == nil || member.On() == "" {
		return nil, fmt.Errorf("there is no vault %s to observe", task.Vault)
	}
	t := &target{state: state, member: member, trust: recorded.Body.Policy.FindTrust(task.Trust)}
	if t.trust == nil {
		return nil, fmt.Errorf("the policy has no trust %s", task.Trust)
	}
	heads, err := o.Node.Heads()
	if err != nil {
		return nil, err
	}
	seen := vault.Observation{Vault: task.Vault, Member: member.Digest, Policy: task.Policy, Trust: task.Trust, Checks: map[string]string{}, Heads: heads}
	switch {
	case member.On() != t.trust.On():
		seen.Checks = unproven(t.trust, fmt.Errorf("the vault runs on %s, and the trust is for %s", member.On(), t.trust.On()))
	case member.On() == policy.Kubernetes:
		o.pod(ctx, t, &seen)
	default:
		if err := o.machine(ctx, t, &seen); err != nil {
			return nil, err
		}
	}
	organizations := recorded.Body.Policy.Spec.Organizations
	for _, trip := range t.trips {
		if _, err := o.Node.State(ctx, vault.KindTrip, organizations, trip); err != nil {
			return nil, err
		}
	}
	_, err = o.Node.State(ctx, vault.KindObservation, organizations, seen)
	return &seen, err
}

// unproven are the checks of a vault that did not prove who it is.
func unproven(trust *policy.Trust, reason error) map[string]string {
	checks := map[string]string{}
	for _, name := range trust.Checks {
		checks[name] = "not checked, since the vault did not prove who it is"
	}
	checks[policy.CheckIdentity] = reason.Error()
	return checks
}

// machine looks at a vault on AWS.
func (o *Observer) machine(ctx context.Context, t *target, seen *vault.Observation) error {
	if err := o.begin(t); err != nil {
		return err
	}
	if identified := o.identify(ctx, t); identified != nil {
		seen.Checks = unproven(t.trust, identified)
	} else {
		seen.Checks = o.look(ctx, t)
	}
	if err := t.history.save(); err != nil {
		return err
	}
	if t.document != nil {
		seen.Instance = t.document.Instance()
	}
	seen.Covers = t.covers
	return nil
}

// begin takes up what is known of a vault from before.
func (o *Observer) begin(t *target) (err error) {
	if o.Directory == "" || o.Delivery <= 0 {
		return errors.New("an observer needs a directory, and an allowance for the delivery of logs")
	}
	t.first, t.delivery, t.seen = t.member.First, o.Delivery, o.Node.Now()
	for _, fresh := range t.state.Fresh {
		if fresh.Before(t.seen) {
			t.seen = fresh
		}
	}
	t.history, err = openHistory(o.Directory, t.member)
	return err
}

// look makes the checks of a vault that proved who it is. The probe is first,
// since what is looked up after it shows has to be at least as recent, and the
// log files are next, since the other checks need what is in them.
func (o *Observer) look(ctx context.Context, t *target) map[string]string {
	var unseen error
	if slices.Contains(t.trust.Checks, policy.CheckCanaries) {
		unseen = o.probe(ctx, t)
	}
	checks := []struct {
		name string
		make func(context.Context, *target) error
	}{
		{policy.CheckIdentity, func(context.Context, *target) error { return nil }}, {policy.CheckLogs, o.logs}, {policy.CheckMeasurements, o.measurements},
		{policy.CheckKeyPolicy, o.keyPolicy}, {policy.CheckWORM, o.worm},
		{policy.CheckCanaries, func(ctx context.Context, t *target) error { return errors.Join(t.canaries(ctx), unseen) }},
	}
	results := map[string]string{}
	for _, check := range checks {
		if !slices.Contains(t.trust.Checks, check.name) {
			continue
		}
		results[check.name] = ""
		if err := check.make(ctx, t); err != nil {
			results[check.name] = err.Error()
		}
	}
	return results
}

// identify has the vault prove who it is, and takes the credentials that it
// gives. They are good only if AWS says that they are of the enrolled role.
func (o *Observer) identify(ctx context.Context, t *target) error {
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	challenge := vault.Challenge{Vault: t.member.ID(), Nonce: []byte(rand.Text()), Key: key.PublicKey().Bytes()}
	proof, err := o.challenge(ctx, t.member.URL, challenge)
	if err != nil {
		return err
	}
	roots, err := o.Node.Network.Roots()
	if err != nil {
		return err
	}
	if t.document, err = attest.Nitro(proof.Document, roots.Nitro, attest.Recent(o.Node.Now(), 5*time.Minute)); err != nil {
		return err
	}
	if !bytes.Equal(t.document.Nonce, challenge.Nonce) || !bytes.Equal(t.document.UserData, vault.ProofData(challenge, proof.Token, t.member.SignKey)) {
		return errors.New("the attestation document is not for this challenge")
	}
	tokens, err := o.issuer(t.member.AWS.Issuer)
	if err != nil {
		return err
	}
	who, err := tokens.Verify(proof.Token, string(challenge.Nonce))
	if err != nil {
		return err
	}
	place := t.member.AWS
	if who.Account != place.Account || who.Role != place.Role {
		return fmt.Errorf("the vault is %s in account %s, not %s in %s", who.Role, who.Account, place.Role, place.Account)
	}
	if who.Instance != fmt.Sprintf("arn:aws:ec2:%s:%s:instance/%s", place.Region, place.Account, t.document.Instance()) {
		return fmt.Errorf("the identity token is of instance %q, and the attestation document of %s", who.Instance, t.document.Instance())
	}
	return t.assume(ctx, key, proof.Credentials)
}

func (o *Observer) challenge(ctx context.Context, url string, challenge vault.Challenge) (*vault.Proof, error) {
	signed, err := vault.NewSigned(vault.KindChallenge, o.Node.Origin(), o.Node.Now(), nil, challenge)
	if err != nil {
		return nil, err
	}
	if err := signed.Sign(o.Node.Signer); err != nil {
		return nil, err
	}
	body, err := json.Marshal(signed)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(url, "/")+"/v1/prove", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	response, err := o.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the vault does not prove what it is: status %d: %s", response.StatusCode, bytes.TrimSpace(answer))
	}
	var proof vault.Proof
	return &proof, json.Unmarshal(answer, &proof)
}

func (o *Observer) issuer(name string) (*attest.Tokens, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if known := o.tokens[name]; known != nil {
		return known, nil
	}
	var web *x509.CertPool
	web, err := o.Node.Network.Web()
	if err != nil {
		return nil, err
	}
	tokens, err := attest.NewTokens(name, vault.Audience(o.Node.Signer.Name), web)
	if err != nil {
		return nil, err
	}
	if o.tokens == nil {
		o.tokens = map[string]*attest.Tokens{}
	}
	o.tokens[name] = tokens
	return tokens, nil
}

// SealCredentials encrypts what a vault gives an observer.
func SealCredentials(key []byte, given vault.Credentials) ([]byte, error) {
	text, err := json.Marshal(given)
	if err != nil {
		return nil, err
	}
	return envelope.SealTo(key, []byte(credentialsInfo), text)
}

func (t *target) assume(ctx context.Context, key *ecdh.PrivateKey, sealed []byte) error {
	text, err := envelope.OpenWith(key, []byte(credentialsInfo), sealed)
	if err != nil {
		return fmt.Errorf("the credentials: %w", err)
	}
	var given vault.Credentials
	if err := json.Unmarshal(text, &given); err != nil {
		return err
	}
	t.config, err = config.LoadDefaultConfig(ctx, config.WithRegion(t.member.AWS.Region),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(given.AccessKeyID, given.SecretAccessKey, given.SessionToken)))
	if err != nil {
		return err
	}
	who, err := sts.NewFromConfig(t.config).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return err
	}
	want := "arn:aws:sts::" + t.member.AWS.Account + ":assumed-role/" + lastPart(t.member.AWS.ObserverRole) + "/"
	if aws.ToString(who.Account) != t.member.AWS.Account || !strings.HasPrefix(aws.ToString(who.Arn), want) {
		return fmt.Errorf("the credentials are of %s, not of %s", aws.ToString(who.Arn), t.member.AWS.ObserverRole)
	}
	return nil
}

func lastPart(arn string) string { return arn[strings.LastIndexAny(arn, "/:")+1:] }

// accepted is the release that a document or a log entry matches.
func accepted(trust *policy.Trust, matches func(pcrs map[string]string) bool) bool {
	return slices.ContainsFunc(trust.Measurements, func(m policy.Measurement) bool { return matches(m.PCRs) })
}

func newProbe() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	return "telltale-probe-" + hex.EncodeToString(raw)
}
