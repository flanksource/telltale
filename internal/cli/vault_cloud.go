package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/spf13/cobra"

	cloudaws "github.com/flanksource/commons-db/cloud/aws"
	cloudazure "github.com/flanksource/commons-db/cloud/azure"
	"github.com/flanksource/commons/http/middlewares/awssigv4"

	"github.com/flanksource/telltale/pkg/vault"
	"github.com/flanksource/telltale/pkg/vault/policy"
	"github.com/flanksource/telltale/pkg/vault/provision"
)

// cloudFlags are those of every cloud's init.
type cloudFlags struct {
	vault string
	apply bool
}

func (f *cloudFlags) add(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.vault, "vault", "", "Name of the vault, as the policy has it")
	cmd.Flags().BoolVar(&f.apply, "apply", false, "Make the changes, and not only show them")
	_ = cmd.MarkFlagRequired("vault")
}

func (f *cloudFlags) needs(paths []string) (*provision.Need, error) {
	var policies []*policy.VaultPolicy
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		decoded, err := policy.Decode(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if err := decoded.Validate(); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		policies = append(policies, decoded)
	}
	return provision.Needs(f.vault, policies...)
}

func notes(cmd *cobra.Command, lines ...string) {
	for _, line := range lines {
		if line != "" {
			cmd.PrintErrln(line)
		}
	}
}

func newVaultAWSCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "aws", Short: "Run a vault in an AWS account"}
	var flags cloudFlags
	var region, stack, organization, account string
	start := &cobra.Command{Use: "init <policy.yaml>...", Short: "Make what a vault needs in this AWS account, with CloudFormation", Args: cobra.MinimumNArgs(1),
		Long: `Shows what a vault needs in the AWS account that you are signed in to, and makes it with --apply: its key, its roles, a trail in a bucket that nobody can empty, a canary and a probe. Give it every policy that names the vault.

It ends with the vault's member.yaml. Add the vault's signKey and url to it, and then use "telltale vault enrol".`,
		RunE: func(cmd *cobra.Command, args []string) error {
			need, err := flags.needs(args)
			if err != nil {
				return err
			}
			if flags.apply && account == "" {
				return errors.New("--apply needs --account, since nobody can undo what it does to the logs")
			}
			session, err := awsSession(cmd.Context(), region)
			if err != nil {
				return err
			}
			if stack == "" {
				stack = "telltale-vault-" + flags.vault
			}
			a := provision.AWS{Session: session, Stack: stack, Need: need}
			plan, err := a.Plan(cmd.Context())
			if err != nil {
				return err
			}
			err = describeAWS(cmd, a, plan)
			if account != "" && account != plan.Account {
				err = errors.Join(err, fmt.Errorf("you are signed in to account %s, not to %s", plan.Account, account))
			}
			if err != nil {
				return errors.Join(err, a.Discard(context.WithoutCancel(cmd.Context()), plan))
			}
			if !flags.apply {
				notes(cmd, "Nothing was changed. Add --apply to make this.")
				return a.Discard(cmd.Context(), plan)
			}
			made, err := a.Apply(cmd.Context(), plan)
			if err != nil {
				return err
			}
			notes(cmd, "Start the vault's machine with the instance profile "+made.InstanceProfile+", IMDSv2, no SSH key and no user data.",
				"Add the vault's signKey and url to this, and enrol it:")
			return printYAML(cmd, vault.Member{Organization: organization, Name: flags.vault, Role: vault.RoleVault, ShareKey: made.ShareKey, AWS: &made.AWS})
		}}
	flags.add(start)
	start.Flags().StringVar(&region, "region", "", "AWS region, or else that of your AWS settings")
	start.Flags().StringVar(&account, "account", "", "The AWS account that you mean, which --apply needs")
	start.Flags().StringVar(&stack, "stack", "", "Name of the CloudFormation stack (default telltale-vault-<vault>)")
	start.Flags().StringVar(&organization, "organization", "", "Organization of the vault")
	_ = start.MarkFlagRequired("organization")
	cmd.AddCommand(start)
	return cmd
}

func describeAWS(cmd *cobra.Command, a provision.AWS, plan *provision.AWSPlan) error {
	issuer := ""
	if plan.Issuer == "" {
		issuer = "Every role of the account that has the permission will be able to get identity tokens (outbound web identity federation), which is off now."
	}
	again := ""
	if !plan.Stack.New && len(plan.Stack.Changes) > 0 {
		again = "The vault has to be enrolled again after this."
	}
	notes(cmd, fmt.Sprintf("Stack %s in account %s, region %s:", a.Stack, plan.Account, plan.Region))
	if len(plan.Stack.Changes) == 0 {
		notes(cmd, "It has this template already. That does not say whether somebody changed what it made: observers check that.", issuer)
		return nil
	}
	notes(cmd, fmt.Sprintf("Nobody will be able to delete a log for %d days, not even the account's owner.", a.Need.Days), issuer, again)
	return printRecords(cmd, plan.Stack.Changes)
}

// awsSession is of whoever the AWS settings of this machine sign in.
func awsSession(ctx context.Context, region string) (*cloudaws.Session, error) {
	settings, err := config.LoadDefaultConfig(ctx, func(o *config.LoadOptions) error {
		o.Region = region
		return nil
	})
	if err != nil {
		return nil, err
	}
	options := cloudaws.SessionOptions{Region: settings.Region, Credentials: awssigv4.CredentialsProviderFunc(func(ctx context.Context) (awssigv4.Credentials, error) {
		got, err := settings.Credentials.Retrieve(ctx)
		return awssigv4.Credentials{AccessKeyID: got.AccessKeyID, SecretAccessKey: got.SecretAccessKey, SessionToken: got.SessionToken, Expires: got.Expires}, err
	})}
	if settings.BaseEndpoint != nil {
		options.ServiceEndpoints = map[string]string{}
		for _, service := range []string{cloudaws.ServiceSTS, cloudaws.ServiceIAM, cloudaws.ServiceKMS, cloudaws.ServiceCloudFormation} {
			options.ServiceEndpoints[service] = *settings.BaseEndpoint
		}
	}
	return cloudaws.NewSession(options)
}

func newVaultAzureCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "azure", Short: "Prepare an Azure subscription for a vault"}
	var flags cloudFlags
	var a provision.Azure
	var options cloudazure.ResourceManagerOptions
	var release string
	start := &cobra.Command{Use: "init <policy.yaml>...", Short: "Make what a vault will need in an Azure subscription, with Bicep", Args: cobra.MinimumNArgs(1),
		Long: `Shows what a vault will need in an Azure subscription, and makes it with --apply: a key that only a machine with the right measurements gets, identities, logs that nobody can delete, a canary and a probe.

A vault can't run in Azure yet, and nothing here can be enrolled. This only prepares the subscription.

--release-policy is a Secure Key Release policy: what the machine has to prove before it gets the key. The measurements in the vault policy are of AWS, so they can't be used for it.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			need, err := flags.needs(args)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(release)
			if err != nil {
				return err
			}
			if a.Release, err = provision.ParseReleasePolicy(data); err != nil {
				return err
			}
			a.Need, options.Credential = need, provision.AzureCredential()
			if a.ResourceGroup == "" {
				a.ResourceGroup = "telltale-vault-" + flags.vault
			}
			if a.Client, err = cloudazure.NewResourceManagerClient(options); err != nil {
				return err
			}
			return initAzure(cmd, a, flags.apply)
		}}
	flags.add(start)
	start.Flags().StringVar(&options.SubscriptionID, "subscription", "", "ID of the subscription")
	start.Flags().StringVar(&options.Endpoint, "endpoint", "", "Azure Resource Manager of another Azure cloud")
	start.Flags().StringVar(&a.Location, "location", "", "Azure region")
	start.Flags().StringVar(&a.ResourceGroup, "resource-group", "", "Resource group to make (default telltale-vault-<vault>)")
	start.Flags().StringVar(&release, "release-policy", "", "File with the Secure Key Release policy")
	start.Flags().BoolVar(&a.Lock, "lock", false, "Lock the retention of the logs for good, once it was made without this")
	_ = start.MarkFlagRequired("subscription")
	_ = start.MarkFlagRequired("location")
	_ = start.MarkFlagRequired("release-policy")
	cmd.AddCommand(start)
	return cmd
}

func initAzure(cmd *cobra.Command, a provision.Azure, apply bool) error {
	changes, err := a.Plan(cmd.Context())
	if err != nil {
		return err
	}
	retention := fmt.Sprintf("Logs are kept for %d days. Until you add --lock in a second run, an administrator can change that.", a.Need.Days)
	if a.Lock {
		retention = fmt.Sprintf("Nobody will be able to delete a log for %d days, and nobody can undo that.", a.Need.Days)
	}
	notes(cmd, "Resource group "+a.ResourceGroup+" in "+a.Location+":", retention)
	var shown []map[string]any
	for _, change := range changes {
		// Azure also lists all that the template says nothing of.
		if change.Type != "Ignore" && change.Type != "NoChange" {
			shown = append(shown, map[string]any{"change": change.Type, "resource": change.ResourceID, "properties": strings.Join(paths(change.Delta), ", ")})
		}
	}
	if len(shown) == 0 {
		notes(cmd, "Azure sees nothing to change.")
	} else if err := printRecords(cmd, shown); err != nil {
		return err
	}
	if !apply {
		notes(cmd, "Nothing was changed. Add --apply to make this.")
		return nil
	}
	made, err := a.Apply(cmd.Context())
	if err != nil {
		return err
	}
	notes(cmd, "Vaults can't run in Azure yet, so there is nothing to enrol. Keep this for later:")
	return printYAML(cmd, map[string]any{"azure": made})
}

func paths(delta []cloudazure.PropertyChange) (names []string) {
	for _, change := range delta {
		names = append(names, change.Path)
	}
	return names
}
