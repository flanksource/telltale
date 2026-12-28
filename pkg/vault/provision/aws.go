package provision

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"text/template"

	cloudaws "github.com/flanksource/commons-db/cloud/aws"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/attest"
)

//go:embed aws.yaml
var awsTemplate string

// AWS is a vault's part of an AWS account.
type AWS struct {
	Session *cloudaws.Session
	// Stack is the name of the CloudFormation stack, and of the trail.
	Stack string
	Need  *Need
}

// AWSPlan is what Apply would do.
type AWSPlan struct {
	Account string
	Region  string
	// Issuer is that of the account's identity tokens. It is empty while the account
	// has them turned off, which Apply changes for the whole account.
	Issuer string
	Stack  *cloudaws.StackPlan
}

// Template is the CloudFormation template for what the vault needs.
func (a AWS) Template() (string, error) {
	values := struct {
		Conditions []string
		Days       int
	}{Days: a.Need.Days}
	for _, release := range a.Need.Releases {
		prefix := "kms:RecipientAttestation:NitroTPMPCR"
		if release.PCRs["0"] != "" {
			prefix = "kms:RecipientAttestation:PCR"
		}
		measured := map[string]string{}
		for index, value := range release.PCRs {
			measured[prefix+index] = value
		}
		// JSON is also YAML.
		condition, err := json.Marshal(map[string]any{"StringEqualsIgnoreCase": measured})
		if err != nil {
			return "", err
		}
		values.Conditions = append(values.Conditions, string(condition))
	}
	parsed, err := template.New("aws").Parse(awsTemplate)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	err = parsed.Execute(&out, values)
	return out.String(), err
}

// Plan has AWS work out what would change. Follow it with Apply or Discard.
func (a AWS) Plan(ctx context.Context) (*AWSPlan, error) {
	body, err := a.Template()
	if err != nil {
		return nil, err
	}
	caller, err := a.Session.STS().GetCallerIdentity(ctx)
	if err != nil {
		return nil, err
	}
	plan := &AWSPlan{Account: caller.Account, Region: a.Session.Region()}
	if plan.Issuer, err = a.Session.IAM().OutboundIssuer(ctx); err != nil {
		return nil, err
	}
	plan.Stack, err = a.Session.CloudFormation().Plan(ctx, cloudaws.StackTemplate{Name: a.Stack, Body: body, Capabilities: []string{cloudaws.CapabilityIAM}})
	return plan, err
}

// Discard leaves everything as it is.
func (a AWS) Discard(ctx context.Context, plan *AWSPlan) error {
	return a.Session.CloudFormation().Discard(ctx, plan.Stack)
}

// AWSResult is what a vault in AWS is enrolled with.
type AWSResult struct {
	AWS      vault.AWS
	ShareKey []byte
	SignKey  []byte
	// Signs is the ARN of the key that the vault signs with, for its settings.
	Signs string
	// InstanceProfile is for the vault's machine, which needs IMDSv2, and neither an
	// SSH key nor user data.
	InstanceProfile string
}

// Apply carries out a plan. It changes the setting of the whole account last, so that
// this stays off when something else fails.
func (a AWS) Apply(ctx context.Context, plan *AWSPlan) (*AWSResult, error) {
	stack, err := a.Session.CloudFormation().Apply(ctx, plan.Stack)
	if err != nil {
		return nil, errors.Join(err, a.Discard(context.WithoutCancel(ctx), plan))
	}
	for _, name := range []string{"Role", "InstanceProfile", "ObserverRole", "Key", "SigningKey", "Trail", "Bucket", "Canary", "Probe"} {
		if stack.Outputs[name] == "" {
			return nil, fmt.Errorf("stack %s has no output %s", stack.Name, name)
		}
	}
	der, err := a.Session.KMS().GetPublicKey(ctx, stack.Outputs["Key"])
	if err != nil {
		return nil, err
	}
	public, err := attest.ParseP256(der)
	if err != nil {
		return nil, err
	}
	if der, err = a.Session.KMS().GetPublicKey(ctx, stack.Outputs["SigningKey"]); err != nil {
		return nil, err
	}
	signKey, err := pointOf(der)
	if err != nil {
		return nil, err
	}
	issuer := plan.Issuer
	if issuer == "" {
		if issuer, err = a.Session.IAM().EnableOutboundIssuer(ctx); err != nil {
			return nil, fmt.Errorf("the stack is made, and turning on the account's identity tokens failed: %w", err)
		}
		if issuer == "" {
			return nil, errors.New("AWS did not say who issues the account's identity tokens")
		}
	}
	return &AWSResult{ShareKey: public.Bytes(), SignKey: signKey, Signs: stack.Outputs["SigningKey"], InstanceProfile: stack.Outputs["InstanceProfile"], AWS: vault.AWS{
		Account: plan.Account, Region: plan.Region, Issuer: issuer,
		Role: stack.Outputs["Role"], ObserverRole: stack.Outputs["ObserverRole"], Key: stack.Outputs["Key"],
		Trail: stack.Outputs["Trail"], Bucket: stack.Outputs["Bucket"], Canaries: []string{stack.Outputs["Canary"]}, Probe: stack.Outputs["Probe"],
	}}, nil
}
