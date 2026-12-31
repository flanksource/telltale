package vault

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/flanksource/telltale/pkg/vault/attest"
	"github.com/flanksource/telltale/pkg/vault/envelope"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/policy"
)

// Genesis is the first entry of a ledger: who administers the organization, and
// how many of them have to sign its members and policies.
type Genesis struct {
	Organization string  `json:"organization"`
	Admins       []Admin `json:"admins"`
	Need         int     `json:"need"`
}

type Admin struct {
	Name string `json:"name"`
	Key  []byte `json:"key"`
}

func (g Genesis) validate() error {
	if g.Need < 1 || g.Need > len(g.Admins) {
		return fmt.Errorf("%s needs %d of its %d administrators", g.Organization, g.Need, len(g.Admins))
	}
	for i, admin := range g.Admins {
		if admin.Name == "" || strings.ContainsAny(admin.Name, "/ ") || !onP256(admin.Key) {
			return fmt.Errorf("administrator %q of %s needs a name and a P-256 key", admin.Name, g.Organization)
		}
		if slices.ContainsFunc(g.Admins[:i], func(a Admin) bool { return a.Name == admin.Name || string(a.Key) == string(admin.Key) }) {
			return fmt.Errorf("administrator %s of %s is there twice", admin.Name, g.Organization)
		}
	}
	return nil
}

// IsSignKey says whether that is the public half of a key that signs.
func IsSignKey(point []byte) bool { return onP256(point) }

func onP256(point []byte) bool {
	_, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
	return err == nil
}

// Role is what a member does.
type Role string

const (
	// Holder is a person's device.
	RoleDevice Role = "device"
	// RoleVault is in the cloud. It holds shares, and can be an executor.
	RoleVault Role = "vault"
	// RoleObserver checks vaults, and holds nothing.
	RoleObserver Role = "observer"
	// RoleRequester only asks, such as a deploy job or an access broker.
	RoleRequester Role = "requester"
	// RoleHub reads for its organization, to tell people what waits for them. It
	// states nothing.
	RoleHub Role = "hub"
)

// Member is somebody whom an organization's administrators enrolled.
type Member struct {
	Organization string `json:"organization"`
	Name         string `json:"name"`
	Role         Role   `json:"role"`
	// Person is whose device it is.
	Person string `json:"person,omitempty"`
	// SignKey signs the member's statements. ShareKey opens its shares.
	SignKey  []byte  `json:"signKey"`
	ShareKey []byte  `json:"shareKey,omitempty"`
	Device   *Device `json:"device,omitempty"`
	URL      string  `json:"url,omitempty"`
	AWS      *AWS    `json:"aws,omitempty"`
	// Kubernetes is in place of AWS, for a vault that is a pod.
	Kubernetes *Kubernetes `json:"kubernetes,omitempty"`
}

// Platform is what a device is.
type Platform string

const (
	IOS   Platform = "ios"
	MacOS Platform = "macos"
	// Simulated is a program in place of a phone, for tests.
	Simulated Platform = "simulated"
)

// Device is the evidence that a device's keys are in our genuine app. A Mac can be
// without it, and then nothing shows what holds its keys.
type Device struct {
	Platform    Platform `json:"platform"`
	AppID       string   `json:"appId,omitempty"`
	Attestation []byte   `json:"attestation,omitempty"`
}

// Attested reports whether there is evidence, which was checked when it enrolled.
func (d *Device) Attested() bool { return len(d.Attestation) > 0 }

// AWS is where a vault is, and what observers look at. It is part of what the
// administrators sign, so a vault cannot point them to something else.
type AWS struct {
	Account string `json:"account"`
	Region  string `json:"region"`
	// Issuer is that of the account's identity tokens.
	Issuer string `json:"issuer"`
	// Role is the vault's own, and ObserverRole what observers get to use.
	Role         string `json:"role"`
	ObserverRole string `json:"observerRole"`
	Key          string `json:"key"`
	Trail        string `json:"trail"`
	Bucket       string `json:"bucket"`
	// Canaries are secrets that nobody ever reads. Probe is one that observers
	// read, to see that the log shows it.
	Canaries []string `json:"canaries"`
	Probe    string   `json:"probe"`
}

// ID is organization/name.
func (m *Member) ID() string { return m.Organization + "/" + m.Name }

// Digest is what a policy names a member by.
func (m *Member) Digest() (string, error) {
	text, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:]), nil
}

// ClientDataHash is what a device's app vouches for: whose it is, and its keys.
func (m *Member) ClientDataHash() ([]byte, error) {
	text, err := json.Marshal([]any{"telltale vault device v1", m.Organization, m.Name, m.Person, m.SignKey, m.ShareKey})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(text)
	return sum[:], nil
}

func (m *Member) validate(network *Network, at time.Time, roots *x509.CertPool) error {
	if m.Name == "" || strings.ContainsAny(m.Name, "/ \n") || !onP256(m.SignKey) {
		return errors.New("a member needs a name and a P-256 key to sign with")
	}
	if holds := m.Role == RoleDevice || m.Role == RoleVault; holds != onP256(m.ShareKey) {
		return errors.New("devices and vaults need a P-256 key for shares, and only they")
	}
	if string(m.ShareKey) == string(m.SignKey) {
		return errors.New("a member's two keys are the same")
	}
	if (m.Role == RoleDevice) != (m.Device != nil) || (m.Role == RoleDevice) != (m.Person != "") {
		return errors.New("devices need a person and what they are, and only they")
	}
	if (m.Role == RoleVault) != (m.On() != "") || (m.Role == RoleVault) != (m.URL != "") {
		return errors.New("vaults need a URL and either an AWS account or a Kubernetes cluster, and only they")
	}
	if m.AWS != nil && m.Kubernetes != nil {
		return errors.New("a vault is on AWS or on Kubernetes, and never on both")
	}
	switch m.Role {
	case RoleDevice:
		return m.validateDevice(network, at, roots)
	case RoleVault:
		if m.Kubernetes != nil {
			return errors.Join(network.private(m.URL), m.Kubernetes.validate())
		}
		return errors.Join(network.private(m.URL), m.AWS.validate())
	case RoleObserver, RoleRequester, RoleHub:
		return nil
	}
	return fmt.Errorf("there is no role %q", m.Role)
}

func (m *Member) validateDevice(network *Network, at time.Time, roots *x509.CertPool) error {
	if !m.Device.Attested() {
		if m.Device.Platform != MacOS {
			return fmt.Errorf("a device of %q needs Apple's evidence: only a Mac can be without", m.Device.Platform)
		}
		if m.Device.AppID != "" {
			return fmt.Errorf("nothing shows that the Mac's app is %s: leave its ID out, or give Apple's evidence", m.Device.AppID)
		}
		return nil
	}
	environment := network.Environment()
	if !slices.Contains(network.Apps, m.Device.AppID) {
		return fmt.Errorf("the device's app is %s, and the network accepts only %q", m.Device.AppID, network.Apps)
	}
	if environment == ledger.Production && m.Device.Platform == Simulated {
		return fmt.Errorf("a production ledger does not accept a device of %q", m.Device.Platform)
	}
	hash, err := m.ClientDataHash()
	if err != nil {
		return err
	}
	return attest.Apple(attest.AppAttest{Object: m.Device.Attestation, AppID: m.Device.AppID, ClientDataHash: hash,
		Mac: m.Device.Platform == MacOS, Development: environment == ledger.Test, At: at}, roots)
}

func (a *AWS) validate() error {
	for name, value := range map[string]string{"account": a.Account, "region": a.Region, "issuer": a.Issuer, "role": a.Role, "observerRole": a.ObserverRole, "key": a.Key, "trail": a.Trail, "bucket": a.Bucket, "probe": a.Probe} {
		if value == "" {
			return fmt.Errorf("a vault on AWS needs its %s", name)
		}
	}
	for _, name := range append([]string{a.Role, a.ObserverRole, a.Key, a.Trail, a.Probe}, a.Canaries...) {
		if parts := strings.SplitN(name, ":", 6); len(parts) != 6 || parts[0] != "arn" || parts[4] != a.Account {
			return fmt.Errorf("%q is not the ARN of something in account %s", name, a.Account)
		}
	}
	if len(a.Canaries) == 0 || slices.Contains(a.Canaries, a.Probe) {
		return errors.New("a vault on AWS needs canaries, and a probe that is none of them")
	}
	return nil
}

// Suspend takes a member out at once. Any administrator can.
type Suspend struct {
	Member string `json:"member"`
	Reason string `json:"reason"`
}

// Policy is a VaultPolicy, and the digests of the members it was signed for.
type Policy struct {
	Policy  policy.VaultPolicy `json:"policy"`
	Members map[string]string  `json:"members"`
}

// Request is exactly what somebody wants done.
type Request struct {
	Secret string `json:"secret"`
	// Envelope and Policy are the ID and digest of those in force.
	Envelope  string         `json:"envelope"`
	Policy    string         `json:"policy"`
	Operation string         `json:"operation"`
	Input     map[string]any `json:"input"`
	Reason    string         `json:"reason"`
	// Executor is the vault that has to do it, as organization/name.
	Executor string `json:"executor"`
	// ResultKey is a P-256 key that the result is encrypted to.
	ResultKey []byte    `json:"resultKey"`
	Expires   time.Time `json:"expires"`
}

// Offer is an executor's key for one request, and the proof that it is in a
// vault that may have it.
type Offer struct {
	Request string `json:"request"`
	Key     []byte `json:"key"`
	// Document is one of the Nitro hypervisor, or a token of the pod's cluster.
	Document []byte `json:"document"`
}

// OfferData is what the document of an offer has to have as its user data, and a
// token as its audience.
func OfferData(request string, key, signKey []byte) []byte {
	text, _ := json.Marshal([]any{"telltale vault offer v1", request, key, signKey})
	sum := sha256.Sum256(text)
	return sum[:]
}

// Release says that a holder gave its share, by the share's hash.
type Release struct {
	Request string `json:"request"`
	Offer   string `json:"offer"`
	Share   string `json:"share"`
}

// ShareHash is what a Release names a share by.
func ShareHash(share envelope.Released) string {
	sum := sha256.Sum256(share.Sealed)
	return hex.EncodeToString(sum[:])
}

type Refusal struct {
	Request string `json:"request"`
	Reason  string `json:"reason"`
}

// Use is recorded before an executor acts, and only once for a request.
type Use struct {
	Request string `json:"request"`
	Offer   string `json:"offer"`
}

// Result is what came of it. Sealed is for the requester alone.
type Result struct {
	Request string `json:"request"`
	Sealed  []byte `json:"sealed,omitempty"`
	Error   string `json:"error,omitempty"`
}

// Observation is what an observer saw of a vault, for one trust of a policy.
type Observation struct {
	Vault  string `json:"vault"`
	Member string `json:"member"`
	Policy string `json:"policy"`
	Trust  string `json:"trust"`
	// Checks has why each failed, or nothing where it passed.
	Checks   map[string]string `json:"checks"`
	Instance string            `json:"instance"`
	// Covers is until when the vault's log is known to show everything.
	Covers time.Time     `json:"covers"`
	Heads  []ledger.Head `json:"heads"`
	// Reported is what a pod runs, by the word of its cluster.
	Reported *Reported `json:"reported,omitempty"`
}

// Trip is a canary that somebody used. It stays until it is cleared.
type Trip struct {
	Vault  string    `json:"vault"`
	Canary string    `json:"canary"`
	Event  string    `json:"event"`
	Who    string    `json:"who"`
	When   time.Time `json:"when"`
}

// Clear ends a trip. Administrators of every affected organization sign it.
type Clear struct {
	Trip   string `json:"trip"`
	Reason string `json:"reason"`
}

// Challenge asks a vault to prove what it is.
type Challenge struct {
	Vault string `json:"vault"`
	Nonce []byte `json:"nonce"`
	// Key is a P-256 key that the credentials are encrypted to.
	Key []byte `json:"key"`
}

// Proof is the answer.
type Proof struct {
	Document []byte `json:"document"`
	Token    string `json:"token"`
	// Credentials are those of the observer's role, encrypted.
	Credentials []byte `json:"credentials"`
}

// Credentials are temporary ones for AWS.
type Credentials struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken"`
}

// ProofData is what the document of a proof has to have as its user data.
func ProofData(challenge Challenge, token string, signKey []byte) []byte {
	text, _ := json.Marshal([]any{"telltale vault proof v1", challenge, token, signKey})
	sum := sha256.Sum256(text)
	return sum[:]
}

// Audience is the aud of the identity token for an observer.
func Audience(observer string) string { return "telltale-vault:" + observer }

// SharePoint is a key for shares as members are known by.
func SharePoint(key *ecdh.PublicKey) []byte { return key.Bytes() }

// CheckMember checks what administrators are about to enrol, as every ledger
// will.
func (n *Network) CheckMember(m *Member, at time.Time) error {
	roots, err := n.Roots()
	if err != nil {
		return err
	}
	return m.validate(n, at, roots.Apple)
}
