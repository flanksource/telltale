// Package policy implements the VaultPolicy custom resource: which holders have
// to agree before a secret is used, what they must be able to prove, and what it
// can be used for.
package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/flanksource/commons-db/types"
	egress "github.com/flanksource/telltale/pkg/proxy/policy"
)

// The resource's kind, in the group and version of EgressPolicy.
const (
	Kind    = "VaultPolicy"
	Plural  = "vaultpolicies"
	CRDFile = "crds/" + egress.Group + "_" + Plural + ".yaml"
)

// VaultPolicy says who has to agree to the use of Secrets.
type VaultPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              Spec `json:"spec"`
}

type Spec struct {
	Description string `json:"description,omitempty" clicky:"title=Description,desc=What the policy is for"`
	// Revision orders the versions of a policy. A higher one replaces a lower.
	Revision int `json:"revision" clicky:"required,title=Revision,desc=Counts up with every change; the highest that every organization signed is in force"`
	// Organizations share the secrets. Administrators of each sign the policy.
	Organizations []string `json:"organizations" clicky:"required,title=Organizations,desc=Those who share the secrets and have to sign this policy"`
	Secrets       []string `json:"secrets" clicky:"required,title=Secrets,desc=Names of the secrets that this policy is for"`
	Keys          []Key    `json:"keys,omitempty" clicky:"title=Keys,desc=Access broker signing keys in place of groups and trust and executors; choose exactly one of kms or valueFrom per secret"`
	// Groups are all required. In each, Need of its Members have to agree.
	Groups []Group `json:"groups" clicky:"title=Groups,desc=Holders of shares; every group is required. Needed without keys"`
	// Threshold has holders sign with their shares, so that no vault ever has the
	// secret. It is left out of the JSON when it is false, so that policies from before
	// there was one keep their digests.
	Threshold bool `json:"threshold,omitempty" clicky:"title=Threshold signing,desc=Holders sign with their shares and nobody rebuilds the secret; for the RSA key of a GitHub App and operations of the kind issue"`
	// AcceptSingleProvider accepts that one cloud provider could satisfy every
	// group of vaults.
	AcceptSingleProvider bool `json:"acceptSingleProvider,omitempty" clicky:"title=Accept a single provider,desc=Accept that one cloud provider could satisfy every group of cloud vaults"`
	// RequireAttestedDevices is left out of the JSON when it is false, so that policies
	// from before it keep their digests.
	RequireAttestedDevices bool    `json:"requireAttestedDevices,omitempty" clicky:"title=Require attested devices,desc=Refuse devices without Apple's proof that their keys are in the genuine app such as Macs today"`
	Trust                  []Trust `json:"trust" clicky:"title=Trust,desc=What cloud vaults must have been seen to be. Needed without keys"`
	// Witnesses are vaults that have to have seen what the ledgers say. Without
	// them, everybody relies on whoever runs a ledger.
	Witnesses *Witnesses `json:"witnesses,omitempty" clicky:"title=Witnesses,desc=Cloud vaults that have to have cosigned the ledgers; without them whoever runs a ledger could show two versions of it"`
	// Vaults names the Trust that holders in the cloud need.
	Vaults     string      `json:"vaults,omitempty" clicky:"title=Vaults,desc=The trust that cloud holders need"`
	Executors  Executors   `json:"executors" clicky:"title=Executors,desc=Cloud vaults that may use the secret. Needed without keys"`
	Operations []Operation `json:"operations" clicky:"required,title=Operations,desc=What the secret can be used for"`
}

// Key selects the signer for one GitHub App.
type Key struct {
	Secret    string              `json:"secret"`
	KMS       string              `json:"kms,omitempty"`
	ValueFrom *types.EnvVarSource `json:"valueFrom,omitempty"`
}

// JSONSchema exposes only the supported commons-db source. Preserve extra fields
// so maxProperties rejects mixed sources rather than accepting a pruned key.
func (Key) JSONSchema() map[string]any {
	return map[string]any{
		"type": "object", "required": []string{"secret"}, "maxProperties": 2, "x-kubernetes-preserve-unknown-fields": true,
		"oneOf": []any{map[string]any{"required": []string{"kms"}}, map[string]any{"required": []string{"valueFrom"}}},
		"properties": map[string]any{
			"secret": map[string]any{"type": "string", "description": "Name of the secret as in spec.secrets"},
			"kms":    map[string]any{"type": "string", "description": "Version of a Google Cloud KMS key such as gcpkms://projects/p/locations/l/keyRings/r/cryptoKeys/k/cryptoKeyVersions/1"},
			"valueFrom": map[string]any{
				"description": "Sign locally with a Kubernetes Secret instead of KMS",
				"type":        "object", "required": []string{"secretKeyRef"}, "maxProperties": 1, "x-kubernetes-preserve-unknown-fields": true,
				"properties": map[string]any{"secretKeyRef": map[string]any{
					"description": "The broker needs get on this Secret",
					"type":        "object", "required": []string{"name", "key"}, "maxProperties": 2, "x-kubernetes-preserve-unknown-fields": true,
					"properties": map[string]any{
						"name": map[string]any{"type": "string", "description": "Secret in the broker namespace"},
						"key":  map[string]any{"type": "string", "description": "RSA private key in PEM read by the broker"},
					},
				}},
			},
		},
	}
}

// Group is holders, of whom Need have to agree.
type Group struct {
	Name    string   `json:"name" clicky:"required,title=Name,desc=Name of the group; each has one of its own"`
	Need    int      `json:"need" clicky:"required,title=Need,desc=How many of the members have to agree"`
	Members []string `json:"members" clicky:"required,title=Members,desc=Names of enrolled devices or vaults"`
}

// The checks that observers make of a cloud vault.
const (
	CheckIdentity     = "identity"
	CheckMeasurements = "measurements"
	CheckKeyPolicy    = "key-policy"
	CheckWORM         = "worm"
	CheckLogs         = "log-integrity"
	CheckCanaries     = "canaries"
)

// Checks are all of them.
var Checks = []string{CheckIdentity, CheckMeasurements, CheckKeyPolicy, CheckWORM, CheckLogs, CheckCanaries}

// Platform is what vouches for a vault.
type Platform string

const (
	// AWSNitro is a machine that AWS's hardware measures. It is also what a trust
	// means that names none.
	AWSNitro Platform = "aws-nitro"
	// Kubernetes is a pod. Its cluster signs which service account it has, and says
	// which image it runs. Whoever administers the cluster could use its shares.
	Kubernetes Platform = "kubernetes"
)

func (Platform) JSONSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []any{string(AWSNitro), string(Kubernetes)}}
}

// InCluster are the checks that can be made of a vault on Kubernetes.
var InCluster = []string{CheckIdentity, CheckMeasurements}

// Trust is what a cloud vault must have been seen to be, by whom and how
// recently.
type Trust struct {
	Name string `json:"name" clicky:"required,title=Name,desc=Name that vaults and executors.trust refer to"`
	// Platform is left out of the JSON when it is empty, so that policies from before
	// there were others keep their digests.
	Platform Platform `json:"platform,omitempty" clicky:"title=Platform,desc=aws-nitro unless it is given; kubernetes is weaker since whoever administers the cluster could use the vault's shares"`
	Checks   []string `json:"checks" clicky:"required,title=Checks,desc=identity and measurements; with aws-nitro also key-policy and worm and log-integrity and canaries"`
	// Measurements are the releases that are accepted: for each, its PCRs in
	// hexadecimal by their number, or on Kubernetes its image.
	Measurements []Measurement `json:"measurements" clicky:"required,title=Measurements,desc=Accepted releases by their PCR values or their image"`
	// MinRetention is how long logs must be kept where nobody can delete them.
	MinRetention string    `json:"minRetention,omitempty" clicky:"title=Minimum retention,desc=How long logs are kept in compliance mode such as 8760h"`
	Observers    Observers `json:"observers" clicky:"required,title=Observers,desc=Who must have seen it"`
	MaxAge       string    `json:"maxAge" clicky:"required,title=Maximum age,desc=How old an observation can be such as 10m"`
}

// Measurement is one release of the vault.
type Measurement struct {
	Release string            `json:"release" clicky:"required,title=Release,desc=Version of the vault that has these values"`
	PCRs    map[string]string `json:"pcrs,omitempty" clicky:"title=PCRs,desc=Values in hexadecimal by register number; needed for aws-nitro"`
	// Image is the digest of a container image, which the cluster reports and
	// nothing attests.
	Image string `json:"image,omitempty" clicky:"title=Image,desc=Digest of the container image as sha256: and 64 hexadecimal digits; needed for kubernetes"`
}

// Observers says how many have to agree on what they saw. Independent of them
// must be of an organization other than the vault's own.
type Observers struct {
	Need        int `json:"need" clicky:"required,title=Need,desc=How many observers have to agree"`
	Independent int `json:"independent" clicky:"required,title=Independent,desc=How many must be of another organization than the vault"`
}

// Witnesses says how many of its Members have to have cosigned each ledger of the
// policy's organizations. A vault does not count for the ledger of its own
// organization, unless there is only one.
type Witnesses struct {
	Need    int      `json:"need" clicky:"required,title=Need,desc=How many have to have cosigned each ledger; vaults of the ledger's own organization do not count"`
	Members []string `json:"members" clicky:"required,title=Members,desc=Names of enrolled cloud vaults"`
}

type Executors struct {
	Trust   string   `json:"trust" clicky:"required,title=Trust,desc=Name of the trust that they have to meet"`
	Members []string `json:"members" clicky:"required,title=Members,desc=Names of enrolled cloud vaults"`
}

// OperationKind is what a vault does with a secret. None returns it.
type OperationKind string

const (
	// Sign signs a digest with a private key.
	Sign OperationKind = "sign"
	// SignBatch signs each digest of a list with a private key.
	SignBatch OperationKind = "sign-batch"
	// Issue gets a short-lived GitHub App token with the app's key.
	Issue OperationKind = "issue"
	// Call makes one HTTP request with the secret added to it.
	Call OperationKind = "call"
	// Reshare splits the secret again for the policy in force.
	Reshare OperationKind = "reshare"
)

// Signs says whether whoever may do it chooses what is signed.
func (k OperationKind) Signs() bool { return k == Sign || k == SignBatch }

func (OperationKind) JSONSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []any{string(Sign), string(SignBatch), string(Issue), string(Call), string(Reshare)}}
}

// Operation is one use of the secret.
type Operation struct {
	Name string        `json:"name" clicky:"required,title=Name,desc=What a request names it by; each has one of its own"`
	Kind OperationKind `json:"kind" clicky:"required,title=Kind,desc=sign or sign-batch or issue or call or reshare"`
	// Settle is how long a request must have been in the ledger, and seen by an
	// observation, before anybody acts on it.
	Settle string `json:"settle,omitempty" clicky:"title=Settle,desc=How long a request stays in the ledger before anybody acts on it such as 20m"`
	// Policy are Cedar rules on who can ask for it, with what input. Without one
	// that permits, a request is refused. Only administrators can ask to reshare.
	Policy string `json:"policy,omitempty" clicky:"title=Policy,desc=Cedar policies on requests; the input is the context"`
	// GitHub is for issue.
	GitHub *GitHub `json:"github,omitempty" clicky:"title=GitHub,desc=The GitHub App whose private key is the secret; for kind issue"`
	// HTTP is for call.
	HTTP *HTTP `json:"http,omitempty" clicky:"title=HTTP,desc=Where the secret can be sent; for kind call"`
}

// GitHub is an app whose private key is the secret.
type GitHub struct {
	API            string            `json:"api,omitempty" clicky:"title=API,desc=https://api.github.com by default"`
	AppID          string            `json:"appId" clicky:"required,title=App ID,desc=ID of the GitHub App"`
	InstallationID string            `json:"installationId" clicky:"required,title=Installation ID,desc=ID of the App's installation that tokens are for"`
	Permissions    map[string]string `json:"permissions" clicky:"required,title=Permissions,desc=What a token can do such as contents: read"`
}

// HTTP is where the secret can be sent, in one header.
type HTTP struct {
	URL    string `json:"url" clicky:"required,title=URL,desc=The https address that requests go below"`
	Header string `json:"header" clicky:"required,title=Header,desc=Name of the header that the secret is put in"`
	Prefix string `json:"prefix,omitempty" clicky:"title=Prefix,desc=What comes before the secret in the header such as Bearer"`
}

func duration(value string) time.Duration {
	d, _ := time.ParseDuration(value)
	return d
}

// On is the platform that the trust is for.
func (t *Trust) On() Platform {
	if t.Platform == "" {
		return AWSNitro
	}
	return t.Platform
}

// AcceptsImage reports whether a release has the image with a digest.
func (t *Trust) AcceptsImage(digest string) bool {
	return digest != "" && slices.ContainsFunc(t.Measurements, func(m Measurement) bool { return m.Image == digest })
}

// Cautions are what somebody has to know before they agree to the policy.
func (p *VaultPolicy) Cautions() (cautions []string) {
	for i := range p.Spec.Trust {
		t := &p.Spec.Trust[i]
		if t.On() != Kubernetes {
			continue
		}
		if p.Spec.Executors.Trust == t.Name {
			reads := "a secret while they use it"
			if p.Spec.Threshold {
				reads = "what holders sign for them, which proves to GitHub that they are the App until the request expires"
			}
			cautions = append(cautions, fmt.Sprintf("%s can be pods in a Kubernetes cluster, by trust %s. Whoever administers that cluster could read %s.", strings.Join(p.Spec.Executors.Members, ", "), t.Name, reads))
		}
		if p.Spec.Vaults == t.Name {
			cautions = append(cautions, fmt.Sprintf("Vaults that hold shares can be pods in a Kubernetes cluster, by trust %s. Whoever administers that cluster, its nodes or its volumes could use their shares.", t.Name))
		}
	}
	return cautions
}

func (t *Trust) Age() time.Duration           { return duration(t.MaxAge) }
func (t *Trust) Retention() time.Duration     { return duration(t.MinRetention) }
func (o *Operation) Settling() time.Duration  { return duration(o.Settle) }
func (p *VaultPolicy) Has(secret string) bool { return slices.Contains(p.Spec.Secrets, secret) }

// FindTrust is the trust with a name.
func (p *VaultPolicy) FindTrust(name string) *Trust {
	for i := range p.Spec.Trust {
		if p.Spec.Trust[i].Name == name {
			return &p.Spec.Trust[i]
		}
	}
	return nil
}

// FindOperation is the operation with a name.
func (p *VaultPolicy) FindOperation(name string) *Operation {
	for i := range p.Spec.Operations {
		if p.Spec.Operations[i].Name == name {
			return &p.Spec.Operations[i]
		}
	}
	return nil
}

// Members are every holder, executor and witness, each once.
func (p *VaultPolicy) Members() []string {
	names := slices.Clone(p.Spec.Executors.Members)
	for _, g := range p.Spec.Groups {
		names = append(names, g.Members...)
	}
	if p.Spec.Witnesses != nil {
		names = append(names, p.Spec.Witnesses.Members...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// Digest is what everything about a policy is bound to.
func (p *VaultPolicy) Digest() (string, error) {
	text, err := json.Marshal([]any{p.Name, p.Spec})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:]), nil
}

// Decode reads one VaultPolicy from YAML or JSON, refusing unknown fields.
func Decode(data []byte) (*VaultPolicy, error) {
	raw, err := yaml.YAMLToJSONStrict(data)
	if err != nil {
		return nil, fmt.Errorf("decode vault policy: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var decoded VaultPolicy
	if err := decoder.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("decode vault policy: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("decode vault policy: more than one document")
	}
	if decoded.APIVersion != egress.APIVersion || decoded.Kind != Kind {
		return nil, fmt.Errorf("decode vault policy: want apiVersion %s and kind %s, got %q and %q", egress.APIVersion, Kind, decoded.APIVersion, decoded.Kind)
	}
	return &decoded, nil
}
