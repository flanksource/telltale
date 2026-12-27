package accesssetup

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flanksource/commons-db/cloud/gcp"
)

const signer = "roles/cloudkms.signer"

// Key is a place in Google Cloud KMS for a key that was made elsewhere. It is in an
// HSM, and nothing but imported keys can be in it.
type Key struct {
	KMS *gcp.KMSClient
	// Ring is projects/<project>/locations/<location>/keyRings/<id>, and Name the
	// key's in it.
	Ring, Name string
	// Signer is an IAM member that may sign with it, such as
	// serviceAccount:broker@acme-prod.iam.gserviceaccount.com. Without one, who may is
	// left as it is.
	Signer string
	// Poll is how often Cloud KMS is asked whether it is done.
	Poll time.Duration
}

func (k Key) resource() string { return k.Ring + "/cryptoKeys/" + k.Name }

// Plan says what Prepare is going to do.
func (k Key) Plan(ctx context.Context) ([]string, error) {
	var steps []string
	key, err := k.KMS.GetCryptoKey(ctx, k.resource())
	switch {
	case gcp.IsNotFound(err):
		steps = append(steps, "Make the key "+k.resource()+" in an HSM, and its key ring if there is none. Neither can ever be deleted")
	case err != nil:
		return nil, err
	default:
		if err := usable(key); err != nil {
			return nil, err
		}
	}
	if k.Signer != "" {
		steps = append(steps, "Let "+k.Signer+" sign with the key")
	}
	return append(steps, "Make an import job, which ends after three days"), nil
}

func usable(key *gcp.CryptoKey) error {
	if key.Purpose != gcp.KeySign || !key.ImportOnly || key.Template == nil || key.Template.ProtectionLevel != gcp.KeyHSM {
		return fmt.Errorf("%s is there, and is not a key in an HSM that signs and is for imported keys only: give another name", key.Name)
	}
	return nil
}

// Prepare makes the place, and gives an import job that is ready for a key.
func (k Key) Prepare(ctx context.Context) (*gcp.ImportJob, error) {
	if err := k.KMS.CreateKeyRing(ctx, k.Ring); err != nil && !gcp.IsConflict(err) {
		return nil, fmt.Errorf("make the key ring: %w", err)
	}
	if _, err := k.KMS.CreateCryptoKey(ctx, gcp.CryptoKey{Name: k.resource(), Purpose: gcp.KeySign, ImportOnly: true,
		Template: &gcp.CryptoKeyVersion{Algorithm: gcp.KeyRS256, ProtectionLevel: gcp.KeyHSM}}); err != nil && !gcp.IsConflict(err) {
		return nil, fmt.Errorf("make the key: %w", err)
	}
	if k.Signer != "" {
		policy, err := k.KMS.GetKeyPolicy(ctx, k.resource())
		if err != nil {
			return nil, fmt.Errorf("read who may use the key: %w", err)
		}
		if policy.Grant(signer, k.Signer) {
			if err := k.KMS.SetKeyPolicy(ctx, k.resource(), *policy); err != nil {
				return nil, fmt.Errorf("let %s sign with the key: %w", k.Signer, err)
			}
		}
	}
	job, err := k.KMS.CreateImportJob(ctx, fmt.Sprintf("%s/importJobs/telltale-%d", k.Ring, time.Now().UnixNano()), gcp.KeyHSM)
	if err != nil {
		return nil, fmt.Errorf("make the import job: %w", err)
	}
	for job.State == gcp.ImportJobPending {
		if err := wait(ctx, k.Poll); err != nil {
			return nil, err
		}
		if job, err = k.KMS.GetImportJob(ctx, job.Name); err != nil {
			return nil, err
		}
	}
	return job, nil
}

// Import puts a private key in PEM there, and gives its version. It is not done
// before Cloud KMS shows the public half of the same key.
func (k Key) Import(ctx context.Context, job *gcp.ImportJob, text string) (string, error) {
	private, err := jwt.ParseRSAPrivateKeyFromPEM([]byte(text))
	if err != nil {
		return "", errors.New("GitHub gave a key that is not RSA in PEM")
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return "", err
	}
	defer clear(der)
	version, err := k.KMS.ImportCryptoKeyVersion(ctx, gcp.KeyImport{Key: k.resource(), Job: job, Algorithm: gcp.KeyRS256, PKCS8: der})
	if err != nil {
		// Its answer may have been lost, and the key be there.
		lost := err
		if version, err = k.having(ctx, &private.PublicKey); err != nil || version == nil {
			return "", errors.Join(fmt.Errorf("import the key: %w", lost), err)
		}
	}
	for version.State == gcp.VersionPendingImport {
		if err := wait(ctx, k.Poll); err != nil {
			return "", err
		}
		if version, err = k.KMS.GetCryptoKeyVersion(ctx, version.Name); err != nil {
			return "", err
		}
	}
	if version.State != gcp.VersionEnabled {
		return "", fmt.Errorf("import the key: %s is %s: %s", version.Name, version.State, version.ImportFailureReason)
	}
	same, err := k.same(ctx, version.Name, &private.PublicKey)
	if err != nil {
		return "", err
	}
	if !same {
		return "", fmt.Errorf("%s is not the key that was imported", version.Name)
	}
	return version.Name, nil
}

func (k Key) having(ctx context.Context, public *rsa.PublicKey) (*gcp.CryptoKeyVersion, error) {
	versions, err := k.KMS.ListCryptoKeyVersions(ctx, k.resource())
	if err != nil {
		return nil, err
	}
	for _, version := range versions {
		if version.State != gcp.VersionEnabled {
			continue
		}
		if same, err := k.same(ctx, version.Name, public); err != nil || same {
			return &version, err
		}
	}
	return nil, nil
}

func (k Key) same(ctx context.Context, version string, public *rsa.PublicKey) (bool, error) {
	text, err := k.KMS.GetPublicKey(ctx, version)
	if err != nil {
		return false, err
	}
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return false, fmt.Errorf("the public key of %s is not PEM", version)
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return false, err
	}
	return public.Equal(parsed), nil
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-time.After(d):
		return nil
	}
}
