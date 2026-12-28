package provision

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/flanksource/commons-db/cloud/aws"
	"github.com/flanksource/commons-db/cloud/gcp"
	"github.com/flanksource/commons-db/connection"

	"github.com/flanksource/telltale/pkg/vault/keys/awskms"
	"github.com/flanksource/telltale/pkg/vault/keys/gcpkms"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// KeyUse is what a key in a cloud's key service is for.
type KeyUse string

const (
	// ToSign is for a service or job to sign with.
	ToSign KeyUse = "signing"
	// ToStore encrypts what a service keeps, such as the seed of a ledger.
	ToStore KeyUse = "storage"
)

// CloudKey is a key to make in the key service of a cloud, or one that is there.
type CloudKey struct {
	// Name is whose key it is, such as acme/deploy. A second run finds the same key by it.
	Name string
	For  KeyUse
	// Allow may use the key: ARNs of roles or users in AWS, and IAM members such as
	// serviceAccount:… in Google Cloud.
	Allow []string
	// ID is one that is there, in place of Name.
	ID string
}

// KeyPlan is what Make would do.
type KeyPlan struct {
	// Where is the account and region, or the project and location.
	Where string `json:"where"`
	// ID is that of a key that is there.
	ID    string   `json:"id,omitempty"`
	Steps []string `json:"steps"`
	Notes []string `json:"notes,omitempty"`
}

// MadeKey is a key that works. SignKey is only there for one to sign with.
type MadeKey struct {
	SignKey []byte      `json:"signKey,omitempty"`
	Key     service.Key `json:"key"`
}

var keyOwner = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*/[a-z0-9][a-z0-9-]*$`)

// Validate finds what no cloud could make.
func (k *CloudKey) Validate() error {
	if k.For != ToSign && k.For != ToStore {
		return fmt.Errorf("a key is for %s or %s, and not for %q", ToSign, ToStore, k.For)
	}
	switch {
	case k.ID != "" && (k.Name != "" || len(k.Allow) > 0):
		return errors.New("a key that is there keeps its name and who may use it: give only its ID")
	case k.ID != "":
		return nil
	case !keyOwner.MatchString(k.Name):
		return fmt.Errorf("the key needs the name of whose it is, as organization/name, and not %q", k.Name)
	case len(k.Allow) == 0:
		return errors.New("say who may use the key, or nobody can")
	}
	return nil
}

// named is the name of the key itself. A vault in a pod has one of each use.
func (k *CloudKey) named() string {
	if k.For == ToStore {
		return k.Name + "-storage"
	}
	return k.Name
}

// AWSKey makes a key in AWS KMS.
type AWSKey struct {
	Session *aws.Session
	CloudKey
}

func (k *AWSKey) alias() string { return "alias/telltale/" + k.named() }

var awsPrincipal = regexp.MustCompile(`^arn:(aws[a-z-]*):iam::(\d{12}):(role|user)/.+$`)

// there is the key that has the name or ID, if there is one.
func (k *AWSKey) there(ctx context.Context) (*aws.KMSKey, error) {
	id := k.ID
	if id == "" {
		id = k.alias()
	}
	key, err := k.Session.KMS().DescribeKey(ctx, id)
	if k.ID == "" && aws.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look for key %s: %w", id, err)
	}
	usage, spec := k.kind()
	if key.Usage != usage || key.Spec != spec {
		return nil, fmt.Errorf("key %s is there and can't be used for this: it is %s of %s, and has to be %s of %s", id, key.Usage, key.Spec, usage, spec)
	}
	if key.State != "Enabled" {
		return nil, fmt.Errorf("key %s is there and can't be used: it is %s", id, key.State)
	}
	return key, nil
}

// Validate finds what AWS could not make, or would make for everybody.
func (k *AWSKey) Validate() error {
	for _, principal := range k.Allow {
		if !awsPrincipal.MatchString(principal) {
			return fmt.Errorf("%s is not the ARN of a role or user, such as arn:aws:iam::123456789012:role/deploy", principal)
		}
	}
	return k.CloudKey.Validate()
}

func (k *AWSKey) kind() (usage, spec string) {
	if k.For == ToStore {
		return aws.KMSEncryptDecrypt, aws.KMSSymmetric
	}
	return aws.KMSSignVerify, aws.KMSECP256
}

// Plan says what Make would do, and changes nothing.
func (k *AWSKey) Plan(ctx context.Context) (*KeyPlan, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	who, err := k.Session.STS().GetCallerIdentity(ctx)
	if err != nil {
		return nil, fmt.Errorf("ask AWS who is signed in: %w", err)
	}
	plan := &KeyPlan{Where: "account " + who.Account + ", region " + k.Session.Region()}
	key, err := k.there(ctx)
	if err != nil {
		return nil, err
	}
	if key != nil {
		plan.ID, plan.Notes = key.ARN, []string{"The key is there already. Who may use it stays as it is."}
		return plan, nil
	}
	usage, spec := k.kind()
	plan.Steps = []string{fmt.Sprintf("Make a key in AWS KMS (%s, %s), which never leaves it", usage, spec), "Name it " + k.alias()}
	for _, principal := range k.Allow {
		plan.Steps = append(plan.Steps, "Let "+principal+" use it, and nobody else")
	}
	plan.Notes = []string{"The account's administrators can't use the key, but could change who may."}
	return plan, nil
}

// policy lets the account administer the key without using it.
func (k *AWSKey) policy(account string) *aws.PolicyDocument {
	partition := "aws"
	if parts := awsPrincipal.FindStringSubmatch(k.Allow[0]); parts != nil {
		partition = parts[1]
	}
	use := aws.Values{"kms:Sign", "kms:GetPublicKey", "kms:DescribeKey"}
	if k.For == ToStore {
		use = aws.Values{"kms:Encrypt", "kms:Decrypt", "kms:DescribeKey"}
	}
	return &aws.PolicyDocument{Version: aws.PolicyVersion, Statement: aws.Statements{
		{
			Sid: "Administer", Effect: "Allow", Principal: aws.Principals{"AWS": {"arn:" + partition + ":iam::" + account + ":root"}}, Resource: aws.Values{"*"},
			Action: aws.Values{"kms:Describe*", "kms:Get*", "kms:List*", "kms:PutKeyPolicy", "kms:EnableKey", "kms:DisableKey", "kms:UpdateKeyDescription", "kms:UpdateAlias", "kms:CreateAlias", "kms:DeleteAlias", "kms:TagResource", "kms:UntagResource", "kms:ScheduleKeyDeletion", "kms:CancelKeyDeletion"},
		},
		{Sid: "Use", Effect: "Allow", Principal: aws.Principals{"AWS": k.Allow}, Resource: aws.Values{"*"}, Action: use},
	}}
}

// Make makes what Plan said, or takes the key that is there.
func (k *AWSKey) Make(ctx context.Context) (*MadeKey, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	key, err := k.there(ctx)
	if err != nil {
		return nil, err
	}
	if key == nil {
		who, err := k.Session.STS().GetCallerIdentity(ctx)
		if err != nil {
			return nil, err
		}
		usage, spec := k.kind()
		kms := k.Session.KMS()
		if key, err = kms.CreateKey(ctx, aws.KMSKey{Description: "Telltale vault: " + string(k.For) + " key of " + k.Name, Usage: usage, Spec: spec}, aws.CreateKeyOptions{Policy: k.policy(who.Account), Tags: aws.Tags{{Key: "telltale", Value: k.Name}}}); err != nil {
			return nil, fmt.Errorf("make the key: %w", err)
		}
		if err := kms.CreateAlias(ctx, k.alias(), key.ID); err != nil {
			// Without its name, nobody would find it again, and it costs money.
			return nil, errors.Join(fmt.Errorf("name the key %s: %w", k.alias(), err), kms.ScheduleKeyDeletion(context.WithoutCancel(ctx), key.ID, 7))
		}
	}
	made := service.Key{AWSKMS: &awskms.Place{AWSKMS: connection.AWSKMS{KeyID: key.ARN, AWSConnection: connection.AWSConnection{Region: k.Session.Region()}}}}
	if k.For == ToStore {
		return &MadeKey{Key: made}, nil
	}
	der, err := k.Session.KMS().GetPublicKey(ctx, key.ARN)
	if err != nil {
		return nil, fmt.Errorf("read the public half of key %s: %w", key.ARN, err)
	}
	point, err := pointOf(der)
	return &MadeKey{SignKey: point, Key: made}, err
}

// GCPKey makes a key in Google Cloud KMS.
type GCPKey struct {
	KMS *gcp.KMSClient
	// Ring is projects/<project>/locations/<location>/keyRings/<id>.
	Ring string
	// Poll is how often Cloud KMS is asked whether the key is there.
	Poll time.Duration
	CloudKey
}

const firstVersion = "/cryptoKeyVersions/1"

func (k *GCPKey) resource() string {
	if k.ID != "" {
		name, _, _ := strings.Cut(k.ID, "/cryptoKeyVersions/")
		return name
	}
	return k.Ring + "/cryptoKeys/" + strings.ReplaceAll(k.named(), "/", "-")
}

func (k *GCPKey) kind() (purpose, algorithm, role string) {
	if k.For == ToStore {
		return gcp.KeyEncryptDecrypt, "GOOGLE_SYMMETRIC_ENCRYPTION", "roles/cloudkms.cryptoKeyEncrypterDecrypter"
	}
	return gcp.KeySign, gcp.KeyES256, "roles/cloudkms.signerVerifier"
}

func (k *GCPKey) there(ctx context.Context) (*gcp.CryptoKey, error) {
	key, err := k.KMS.GetCryptoKey(ctx, k.resource())
	if k.ID == "" && gcp.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look for key %s: %w", k.resource(), err)
	}
	purpose, algorithm, _ := k.kind()
	if key.Purpose != purpose || key.Template == nil || key.Template.Algorithm != algorithm {
		got := "nothing that is known"
		if key.Template != nil {
			got = key.Purpose + " with " + key.Template.Algorithm
		}
		return nil, fmt.Errorf("key %s is there and can't be used for this: it is for %s, and has to be for %s with %s", key.Name, got, purpose, algorithm)
	}
	return key, nil
}

var gcpRing = regexp.MustCompile(`^projects/([^/]+)/locations/([^/]+)/keyRings/[A-Za-z0-9_-]{1,63}$`)

// Validate finds what Google Cloud could not make.
func (k *GCPKey) Validate() error {
	if err := k.CloudKey.Validate(); err != nil {
		return err
	}
	if k.ID == "" && !gcpRing.MatchString(k.Ring) {
		return fmt.Errorf("a key in Google Cloud needs its key ring, as projects/<project>/locations/<location>/keyRings/<name>, and not %q", k.Ring)
	}
	for _, member := range k.Allow {
		if !strings.Contains(member, ":") {
			return fmt.Errorf("%s is not an IAM member, such as serviceAccount:deploy@acme.iam.gserviceaccount.com", member)
		}
	}
	return nil
}

// Plan says what Make would do, and changes nothing.
func (k *GCPKey) Plan(ctx context.Context) (*KeyPlan, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	key, err := k.there(ctx)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(k.resource(), "/")
	plan := &KeyPlan{Where: "project " + parts[1] + ", location " + parts[3]}
	purpose, algorithm, role := k.kind()
	if key != nil {
		plan.ID = key.Name
		plan.Notes = append(plan.Notes, "The key is there already.")
	} else {
		plan.Steps = append(plan.Steps, fmt.Sprintf("Make the key %s in an HSM of Google Cloud KMS (%s, %s), which never leaves it, and its key ring if there is none", k.resource(), purpose, algorithm))
		plan.Notes = append(plan.Notes, "Google Cloud never deletes a key or a key ring, and their names can't be used again. A key's versions can be destroyed, which ends their cost.")
	}
	for _, member := range k.Allow {
		plan.Steps = append(plan.Steps, fmt.Sprintf("Let %s use the key (role %s), if it may not yet", member, role))
	}
	return plan, nil
}

// Make makes what Plan said, or takes the key that is there.
func (k *GCPKey) Make(ctx context.Context) (*MadeKey, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	key, err := k.there(ctx)
	if err != nil {
		return nil, err
	}
	purpose, algorithm, role := k.kind()
	if key == nil {
		if err := k.KMS.CreateKeyRing(ctx, k.Ring); err != nil && !gcp.IsConflict(err) {
			return nil, fmt.Errorf("make the key ring: %w", err)
		}
		if _, err := k.KMS.CreateCryptoKey(ctx, gcp.CryptoKey{Name: k.resource(), Purpose: purpose, Template: &gcp.CryptoKeyVersion{Algorithm: algorithm, ProtectionLevel: gcp.KeyHSM}}); err != nil {
			return nil, fmt.Errorf("make the key: %w", err)
		}
	}
	if len(k.Allow) > 0 {
		policy, err := k.KMS.GetKeyPolicy(ctx, k.resource())
		if err != nil {
			return nil, fmt.Errorf("read who may use the key: %w", err)
		}
		changed := false
		for _, member := range k.Allow {
			changed = policy.Grant(role, member) || changed
		}
		if changed {
			if err := k.KMS.SetKeyPolicy(ctx, k.resource(), *policy); err != nil {
				return nil, fmt.Errorf("let %s use the key: %w", strings.Join(k.Allow, ", "), err)
			}
		}
	}
	id := k.resource()
	if k.For == ToStore {
		return &MadeKey{Key: service.Key{GCPKMS: &gcpkms.Place{GCPKMS: connection.GCPKMS{KeyID: id}}}}, nil
	}
	if id += firstVersion; k.ID != "" && strings.Contains(k.ID, "/cryptoKeyVersions/") {
		id = k.ID
	}
	if err := k.ready(ctx, id); err != nil {
		return nil, err
	}
	text, err := k.KMS.GetPublicKey(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read the public half of key %s: %w", id, err)
	}
	point, err := pointOfPEM(text)
	return &MadeKey{SignKey: point, Key: service.Key{GCPKMS: &gcpkms.Place{GCPKMS: connection.GCPKMS{KeyID: id}}}}, err
}

// ready waits for an HSM, which takes a moment to make a key.
func (k *GCPKey) ready(ctx context.Context, id string) error {
	for {
		version, err := k.KMS.GetCryptoKeyVersion(ctx, id)
		if err != nil {
			return err
		}
		switch version.State {
		case gcp.VersionEnabled:
			return nil
		case "PENDING_GENERATION":
		default:
			return fmt.Errorf("key %s can't be used: it is %s", id, version.State)
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(k.Poll):
		}
	}
}
