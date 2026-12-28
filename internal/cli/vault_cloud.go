package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/spf13/cobra"

	cloudaws "github.com/flanksource/commons-db/cloud/aws"
	cloudazure "github.com/flanksource/commons-db/cloud/azure"
	commonshttp "github.com/flanksource/commons/http"
	"github.com/flanksource/commons/http/middlewares"
	"github.com/flanksource/commons/http/middlewares/awssigv4"

	"github.com/flanksource/telltale/internal/calls"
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
		decoded, err := readPolicy(path)
		if err != nil {
			return nil, err
		}
		policies = append(policies, decoded)
	}
	return provision.Needs(f.vault, policies...)
}

func readPolicy(path string) (*policy.VaultPolicy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	decoded, err := policy.Decode(data)
	if err == nil {
		err = decoded.Validate()
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return decoded, nil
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
		Long: `Shows what a vault needs in the AWS account that you are signed in to, and makes it once you agree: its key, its roles, a trail in a bucket that nobody can empty, a canary and a probe. Give it every policy that names the vault.

In a terminal, it asks for what you leave out, and at the end for the ID of the account. Elsewhere it needs the flags, and only makes it with --apply.

It ends with the vault's member.yaml. Add the vault's signKey and url to it, and then use "telltale vault enrol".`,
		RunE: func(cmd *cobra.Command, args []string) error {
			need, err := flags.needs(args)
			if err != nil {
				return err
			}
			if flags.apply && account == "" {
				return errors.New("--apply needs --account, since nobody can undo what it does to the logs")
			}
			session, err := awsSession(cmd.Context(), region, calls.New(tell(cmd)))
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
				kind := "account ID"
				if account != "" {
					// Whoever named it does not have to again.
					kind = ""
				}
				agreed, err := agreeToApply(cmd, kind, plan.Account)
				if err == nil && agreed {
					err = cmd.Flags().Set("account", plan.Account)
				}
				if err != nil || !agreed {
					return errors.Join(err, a.Discard(context.WithoutCancel(cmd.Context()), plan))
				}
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
	cmd.AddCommand(asking(start, askAWS))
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
	template, err := a.Template()
	if err != nil {
		return err
	}
	preview(cmd, "CloudFormation template of "+a.Stack, template)
	notes(cmd, fmt.Sprintf("Nobody will be able to delete a log for %d days, not even the account's owner.", a.Need.Days), issuer, again)
	return previewRecords(cmd, plan.Stack.Changes)
}

// awsSession is of whoever the AWS settings of this machine sign in.
func awsSession(ctx context.Context, region string, announcer *calls.Announcer) (*cloudaws.Session, error) {
	settings, err := config.LoadDefaultConfig(ctx, func(o *config.LoadOptions) error {
		o.Region = region
		return nil
	})
	if err != nil {
		return nil, err
	}
	options := cloudaws.SessionOptions{Region: settings.Region, Customize: announceAWS(announcer), Credentials: awssigv4.CredentialsProviderFunc(func(ctx context.Context) (awssigv4.Credentials, error) {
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
		Long: `Shows what a vault will need in an Azure subscription, and makes it once you agree: a key that only a machine with the right measurements gets, identities, logs that nobody can delete, a canary and a probe.

In a terminal, it asks for what you leave out, and at the end whether to make it. Elsewhere it needs the flags, and only makes it with --apply.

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
			return initAzure(cmd, a, options.SubscriptionID, flags.apply)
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
	cmd.AddCommand(asking(start, askAzure))
	return cmd
}

func initAzure(cmd *cobra.Command, a provision.Azure, subscription string, apply bool) error {
	parameters := a.Parameters()
	parameters["releasePolicy"] = json.RawMessage(a.Release)
	announcer := calls.New(tell(cmd))
	options := []calls.Option{{Name: "subscription", Value: subscription}, {Name: "deployment", Value: a.ResourceGroup}, {Name: "location", Value: a.Location}, {Name: "parameters", Value: parameters}}
	announcer.Made("Azure Resource Manager, What-If of a deployment, which changes nothing", options...)
	changes, err := a.Plan(cmd.Context())
	if err != nil {
		return err
	}
	for _, source := range provision.AzureSource() {
		preview(cmd, "Bicep template "+source.Name, source.Text)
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
	} else if err := previewRecords(cmd, shown); err != nil {
		return err
	}
	if !apply {
		kind := ""
		if a.Lock {
			kind = "subscription ID"
		}
		if agreed, err := agreeToApply(cmd, kind, subscription); err != nil || !agreed {
			return err
		}
	}
	announcer.Made("Azure Resource Manager, create the deployment, and wait for its end", options...)
	made, err := a.Apply(cmd.Context())
	if err != nil {
		return err
	}
	notes(cmd, "Vaults can't run in Azure yet, so there is nothing to enrol. Keep this for later:")
	return printYAML(cmd, map[string]any{"azure": made})
}

// paths are the properties that change, with what they were and will be.
func paths(delta []cloudazure.PropertyChange) (names []string) {
	for _, change := range delta {
		if len(change.Children) > 0 {
			for _, child := range paths(change.Children) {
				names = append(names, change.Path+"."+child)
			}
			continue
		}
		name := change.Path
		// A secret has its content in value.
		if (change.Before != nil || change.After != nil) && !strings.HasSuffix(name, "value") {
			name = fmt.Sprintf("%s: %v → %v", name, change.Before, change.After)
		}
		names = append(names, name)
	}
	return names
}

// previewRecords shows a person what they are asked about, also where the result goes
// into a file. A script gets it with the result, as it always did.
func previewRecords[T any](cmd *cobra.Command, records []T) error {
	if questionsFor(cmd) == nil {
		return printRecords(cmd, records)
	}
	out := cmd.OutOrStdout()
	defer cmd.SetOut(out)
	cmd.SetOut(cmd.ErrOrStderr())
	return printRecords(cmd, records)
}

// preview shows a template as it is.
func preview(cmd *cobra.Command, title, text string) {
	notes(cmd, "", "── "+title+" ──", strings.TrimRight(text, "\n"), "── end of "+title+" ──")
}

// announceAWS says each request to AWS. Those to KMS can have secrets, so only the
// key of one is said.
func announceAWS(announcer *calls.Announcer) func(string, *commonshttp.Client) *commonshttp.Client {
	return func(service string, client *commonshttp.Client) *commonshttp.Client {
		return client.Use(func(next http.RoundTripper) http.RoundTripper {
			return middlewares.RoundTripperFunc(func(r *http.Request) (*http.Response, error) {
				var body []byte
				if r.Body != nil {
					var err error
					body, err = io.ReadAll(r.Body)
					if err = errors.Join(err, r.Body.Close()); err != nil {
						return nil, err
					}
					r.Body = io.NopCloser(bytes.NewReader(body))
				}
				call, options, err := awsCall(service, r.Header.Get("X-Amz-Target"), body)
				if err != nil {
					return nil, err
				}
				announcer.Asked(call, options...)
				return next.RoundTrip(r)
			})
		})
	}
}

func awsCall(service, target string, body []byte) (string, []calls.Option, error) {
	if target != "" {
		var key struct{ KeyId string } //nolint:revive // as AWS spells it
		err := json.Unmarshal(body, &key)
		_, action, _ := strings.Cut(target, ".")
		return "AWS " + service + " " + action, []calls.Option{{Name: "KeyId", Value: key.KeyId}}, err
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return "", nil, err
	}
	var options []calls.Option
	for _, name := range slices.Sorted(maps.Keys(form)) {
		switch name {
		// The tokens only make a request safe to repeat.
		case "Action", "Version", "ClientToken", "ClientRequestToken":
		case "TemplateBody":
			options = append(options, calls.Option{Name: name, Value: fmt.Sprintf("the template, of %d bytes", len(form.Get(name)))})
		default:
			options = append(options, calls.Option{Name: name, Value: form.Get(name)})
		}
	}
	return "AWS " + service + " " + form.Get("Action"), options, nil
}
