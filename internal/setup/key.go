package setup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/flanksource/commons-db/cloud/aws"
	"github.com/flanksource/commons-db/cloud/gcp"

	"github.com/flanksource/telltale/internal/calls"
	"github.com/flanksource/telltale/pkg/vault/keys"
	"github.com/flanksource/telltale/pkg/vault/ledger"
	"github.com/flanksource/telltale/pkg/vault/provision"
	"github.com/flanksource/telltale/pkg/vault/service"
)

// makeKeyTimeout is of all calls for one key.
const makeKeyTimeout = 2 * time.Minute

// Clouds sign in as the server's own identity, which has to be allowed to make keys.
type Clouds struct {
	AWS func(ctx context.Context, region string) (*aws.Session, error)
	GCP func(ctx context.Context) (*gcp.KMSClient, error)
}

func ownClouds() Clouds {
	return Clouds{GCP: provision.GCPKMS, AWS: func(ctx context.Context, region string) (*aws.Session, error) {
		return provision.AWSSession(ctx, region, nil)
	}}
}

// KeyInput is a key to make in the key service of a cloud.
type KeyInput struct {
	// In is aws-kms or gcp-kms.
	In string `json:"in"`
	// Name is whose key it is, as organization/name. The same name finds the same key.
	Name string `json:"name"`
	// For is signing or storage.
	For string `json:"for"`
	// Allow may use the key: ARNs of roles or users, or IAM members of Google Cloud.
	Allow   []string `json:"allow"`
	Region  string   `json:"region,omitempty"`
	KeyRing string   `json:"keyRing,omitempty"`
}

// CloudKey names a key that is there.
type CloudKey struct {
	In     string `json:"in"`
	KeyID  string `json:"keyId"`
	Region string `json:"region,omitempty"`
	// SignKey is the public half of a key to sign with, for its owner's enrolment.
	SignKey []byte `json:"signKey,omitempty"`
}

type keyMaker interface {
	Validate() error
	Plan(context.Context) (*provision.KeyPlan, error)
	Make(context.Context) (*provision.MadeKey, error)
}

// PlanKey is what a key in a cloud needs. It changes nothing there.
func (s *Service) PlanKey(ctx context.Context, token string, in KeyInput) (*Plan, error) {
	if err := s.within(token); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	maker, err := s.keyMaker(ctx, in)
	if err != nil {
		return nil, err
	}
	planned, err := maker.Plan(ctx)
	if err != nil {
		return nil, conflict("This server can't make the key: %s", err)
	}
	p := &plan{key: maker, keyIn: in, result: Result{Next: []Next{}, Files: []File{}}}
	p.shown = Plan{Steps: planned.Steps, Warnings: planned.Notes, Manifests: []Manifest{}}
	if len(p.shown.Steps) == 0 {
		p.shown.Steps = []string{"Use the key that is there: " + planned.ID}
	}
	p.shown.Steps[0] += ", in " + planned.Where
	if p.shown.Warnings == nil {
		p.shown.Warnings = []string{}
	}
	return s.keep(token, p)
}

func (s *Service) keyMaker(ctx context.Context, in KeyInput) (keyMaker, error) {
	key := provision.CloudKey{Name: strings.TrimSpace(in.Name), For: provision.KeyUse(in.For)}
	for _, one := range in.Allow {
		if one = strings.TrimSpace(one); one != "" {
			key.Allow = append(key.Allow, one)
		}
	}
	switch in.In {
	case provision.InAWSKMS:
		maker := &provision.AWSKey{CloudKey: key}
		if err := maker.Validate(); err != nil {
			return nil, wrong("", "%s", err)
		}
		session, err := s.Clouds.AWS(ctx, strings.TrimSpace(in.Region))
		if err != nil {
			return nil, conflict("This server can't sign in to AWS: %s", err)
		}
		maker.Session = session
		return maker, nil
	case provision.InGCPKMS:
		maker := &provision.GCPKey{Ring: strings.TrimSuffix(strings.TrimSpace(in.KeyRing), "/"), Poll: time.Second, CloudKey: key}
		if err := maker.Validate(); err != nil {
			return nil, wrong("", "%s", err)
		}
		kms, err := s.Clouds.GCP(ctx)
		if err != nil {
			return nil, conflict("This server can't sign in to Google Cloud: %s", err)
		}
		maker.KMS = kms
		return maker, nil
	}
	return nil, wrong("in", "A key is in %s or %s.", provision.InAWSKMS, provision.InGCPKMS)
}

// makeKey carries out the plan of a key.
func (s *Service) makeKey(r *run, p *plan) {
	s.tell(r, "Make a key in "+p.keyIn.In, calls.Option{Name: "name", Value: p.keyIn.Name}, calls.Option{Name: "for", Value: p.keyIn.For}, calls.Option{Name: "allow", Value: strings.Join(p.keyIn.Allow, ", ")})
	ctx, cancel := context.WithTimeout(s.life, makeKeyTimeout)
	defer cancel()
	made, err := p.key.Make(ctx)
	if err != nil {
		s.note(r, "failed")
		s.end(r, Failed, fmt.Sprintf("%s\nMake a new plan with the same name to go on: it finds what is there already.", err), p.result)
		return
	}
	s.note(r, "made")
	p.result.Key = &CloudKey{In: p.keyIn.In, SignKey: made.SignKey}
	if made.Key.AWSKMS != nil {
		p.result.Key.KeyID, p.result.Key.Region = made.Key.AWSKMS.KeyID, made.Key.AWSKMS.Region
	} else {
		p.result.Key.KeyID = made.Key.GCPKMS.KeyID
	}
	s.end(r, Done, "", p.result)
}

// storedSeed is the seed as the Secret has it, and the setting that says what encrypted
// it. A ledger for production does not start with one in plain text.
func (s *Service) storedSeed(ctx context.Context, seed []byte, key *CloudKey, environment ledger.Environment) (string, service.Storage, error) {
	plain := encodeSeed(seed)
	if key == nil {
		if environment == ledger.Production {
			return "", nil, wrong("seedKey.keyId", "A production ledger needs a key in a cloud that encrypts its seed.")
		}
		return plain, nil, nil
	}
	id := strings.TrimSpace(key.KeyID)
	if id == "" {
		return "", nil, wrong("seedKey.keyId", "Name the key that encrypts the seed.")
	}
	place, setting, err := provision.StorageKey(key.In, id, strings.TrimSpace(key.Region))
	if err != nil {
		return "", nil, wrong("seedKey.in", "%s", err)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	opened, err := keys.Open(ctx, place, service.SeedPurpose)
	if err != nil {
		return "", nil, wrong("seedKey.keyId", "This server can't use the key: %s", err)
	}
	sealed, err := service.Seal(ctx, opened, []byte(plain))
	if err = errors.Join(err, opened.Close()); err != nil {
		return "", nil, wrong("seedKey.keyId", "This server can't use the key: %s", err)
	}
	return string(sealed), setting, nil
}
