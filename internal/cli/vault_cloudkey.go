package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	cloudgcp "github.com/flanksource/commons-db/cloud/gcp"

	"github.com/flanksource/telltale/internal/calls"
	"github.com/flanksource/telltale/pkg/vault/provision"
)

const (
	inAWSKMS = "aws-kms"
	inGCPKMS = "gcp-kms"
)

// cloudKey is a key for a service or job, in the key service of a cloud.
type cloudKey struct {
	provision.CloudKey
	use, region, ring string
	apply             bool
}

var cloudKeyFlags = []string{"name", "allow", "for", "key-id", "region", "key-ring", "apply"}

func (c *cloudKey) flags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&c.Name, "name", "", "In a cloud: whose key it is, as organization/name")
	f.StringSliceVar(&c.Allow, "allow", nil, "In a cloud: who may use the key, as the ARN of a role or user, or as an IAM member such as serviceAccount:…")
	f.StringVar(&c.use, "for", string(provision.ToSign), "In a cloud: signing, or storage to encrypt what a service keeps")
	f.StringVar(&c.ID, "key-id", "", "In a cloud: a key that is there, in place of --name and --allow")
	f.StringVar(&c.region, "region", "", "With aws-kms: AWS region, or else that of your AWS settings")
	f.StringVar(&c.ring, "key-ring", "", "With gcp-kms: key ring, as projects/<project>/locations/<location>/keyRings/<name>, made if it is not there")
	f.BoolVar(&c.apply, "apply", false, "In a cloud: make the key, and not only show what it takes")
}

// unused finds options that a person's keys do not have.
func (c *cloudKey) unused(cmd *cobra.Command) error {
	for _, name := range cloudKeyFlags {
		if cmd.Flags().Changed(name) {
			return fmt.Errorf("--%s is for --in %s or --in %s", name, inAWSKMS, inGCPKMS)
		}
	}
	return nil
}

type keyMaker interface {
	Plan(context.Context) (*provision.KeyPlan, error)
	Make(context.Context) (*provision.MadeKey, error)
}

func (c *cloudKey) run(cmd *cobra.Command, in string, args []string) error {
	for _, name := range []string{"touch-id", "from"} {
		if cmd.Flags().Changed(name) {
			return fmt.Errorf("--%s is for keys of a person, and not for --in %s", name, in)
		}
	}
	if len(args) > 0 {
		return fmt.Errorf("a key in a cloud has no directory: leave out %s", args[0])
	}
	c.For = provision.KeyUse(c.use)
	maker, err := c.maker(cmd, in)
	if err != nil {
		return err
	}
	plan, err := maker.Plan(cmd.Context())
	if err != nil {
		return err
	}
	c.show(cmd, plan)
	if len(plan.Steps) > 0 && !c.apply {
		if agreed, err := agreeToApply(cmd, "", ""); err != nil || !agreed {
			return err
		}
	}
	made, err := maker.Make(cmd.Context())
	if err != nil {
		return err
	}
	if c.For == provision.ToSign {
		notes(cmd, "Enrol its owner with this signKey, and put key into the owner's settings:")
	}
	return printYAML(cmd, made)
}

func (c *cloudKey) show(cmd *cobra.Command, plan *provision.KeyPlan) {
	notes(cmd, "In "+plan.Where+":")
	numbered(cmd, plan.Steps)
	notes(cmd, plan.Notes...)
}

func (c *cloudKey) maker(cmd *cobra.Command, in string) (keyMaker, error) {
	if in == inAWSKMS {
		if c.ring != "" {
			return nil, errors.New("--key-ring is for --in gcp-kms")
		}
		session, err := awsSession(cmd.Context(), c.region, calls.New(tell(cmd)))
		if err != nil {
			return nil, err
		}
		return &provision.AWSKey{Session: session, CloudKey: c.CloudKey}, nil
	}
	if c.region != "" {
		return nil, errors.New("--region is for --in aws-kms: a key ring of Google Cloud has its location in its name")
	}
	key := &provision.GCPKey{Ring: strings.TrimSuffix(c.ring, "/"), Poll: time.Second, CloudKey: c.CloudKey}
	if err := key.Validate(); err != nil {
		return nil, err
	}
	kms, err := gcpKMS(cmd.Context())
	key.KMS = kms
	return key, err
}

// gcpKMS is Google Cloud KMS for whoever is signed in. Tests have another one.
var gcpKMS = func(ctx context.Context) (*cloudgcp.KMSClient, error) {
	tokens, err := cloudgcp.DefaultTokenSource(ctx, cloudgcp.ScopeKMS)
	if err != nil {
		return nil, fmt.Errorf("%w: sign in with `gcloud auth application-default login`", err)
	}
	return cloudgcp.NewKMSClient(cloudgcp.Options{TokenSource: tokens})
}
