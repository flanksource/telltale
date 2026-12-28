package cli

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	cloudgcp "github.com/flanksource/commons-db/cloud/gcp"

	"github.com/flanksource/telltale/internal/accesssetup"
	"github.com/flanksource/telltale/pkg/access/github"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

// accessSetup makes what a broker needs from others.
type accessSetup struct {
	github accesssetup.GitHub
	google accesssetup.Google
	kms    func(ctx context.Context) (*cloudgcp.KMSClient, error)
	poll   time.Duration
}

func defaultAccessSetup(browse func(string) error) accessSetup {
	return accessSetup{
		github: accesssetup.GitHub{Web: "https://github.com", API: "https://api.github.com", Transport: silentTransport(), Browse: browse, Poll: 5 * time.Second},
		google: accesssetup.Google{Console: "https://console.cloud.google.com", Poll: 500 * time.Millisecond, Patience: 20 * time.Second},
		poll:   2 * time.Second,
		kms: func(ctx context.Context) (*cloudgcp.KMSClient, error) {
			tokens, err := cloudgcp.DefaultTokenSource(ctx, cloudgcp.ScopeKMS)
			if err != nil {
				return nil, fmt.Errorf("%w: sign in with `gcloud auth application-default login`", err)
			}
			return cloudgcp.NewKMSClient(cloudgcp.Options{TokenSource: tokens})
		},
	}
}

func (a accessSetup) commands() []*cobra.Command {
	app := &cobra.Command{Use: "github-app", Short: "GitHub Apps whose tokens an access broker gives out"}
	app.AddCommand(a.githubApp())
	client := &cobra.Command{Use: "oauth-client", Short: "Clients that people sign in with"}
	create := &cobra.Command{Use: "create", Short: "Make a client, and put its secret into a file that SOPS encrypts"}
	create.AddCommand(a.githubClient(), a.googleClient())
	client.AddCommand(create)
	key := &cobra.Command{Use: "signing-key", Short: "The key that an access broker signs with"}
	key.AddCommand(a.signingKey())
	for _, parent := range []*cobra.Command{app, create, key} {
		for _, command := range parent.Commands() {
			inTerminal(command, "acts as the person at this device")
		}
	}
	return []*cobra.Command{app, client, key}
}

func tell(cmd *cobra.Command) func(string, ...any) {
	return func(format string, args ...any) { cmd.PrintErrf(format+"\n", args...) }
}

type appFlags struct {
	app          accesssetup.App
	repositories []string
	secret       string
	ring         string
	signer       string
	namespace    string
	apply        bool
}

func (a accessSetup) githubApp() *cobra.Command {
	var flags appFlags
	cmd := &cobra.Command{
		Use: "create", Short: "Make a GitHub App whose key only Google Cloud KMS has", Args: cobra.NoArgs,
		Long: `Makes a GitHub App in your organization, and puts its key into an HSM of Google Cloud KMS. The key is never on a disk, and cannot be read from there again.

You confirm the App and choose its repositories in your browser. It ends with the VaultPolicy for the App. Without --apply, it only shows what it would do.`,
		Example: `  telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
    --repository storefront --permission administration=write --permission metadata=read \
    --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale-access --apply`,
		RunE: func(cmd *cobra.Command, _ []string) error { return a.createApp(cmd, flags) },
	}
	cmd.Flags().StringVar(&flags.app.Organization, "organization", "", "GitHub organization of the App")
	cmd.Flags().StringVar(&flags.app.Name, "name", "", "Name of the App, which no other on GitHub may have")
	cmd.Flags().StringVar(&flags.app.Homepage, "homepage", "", "Address that says what the App is for")
	cmd.Flags().StringSliceVar(&flags.repositories, "repository", nil, "Repository that it is for, without the owner")
	cmd.Flags().StringToStringVar(&flags.app.Permissions, "permission", nil, "Permission that it has, such as metadata=read")
	cmd.Flags().StringVar(&flags.ring, "key-ring", "", "projects/<project>/locations/<location>/keyRings/<id>, which is made if it is not there")
	cmd.Flags().StringVar(&flags.secret, "secret", "", "Name of the key, and of its secret in the VaultPolicy (default the App's name)")
	cmd.Flags().StringVar(&flags.signer, "signer", "", "IAM member to let sign with the key, such as serviceAccount:broker@acme-prod.iam.gserviceaccount.com")
	cmd.Flags().StringVar(&flags.namespace, "namespace", "", "Namespace of the VaultPolicy")
	cmd.Flags().BoolVar(&flags.apply, "apply", false, "Make the changes, and not only show them")
	for _, name := range []string{"organization", "name", "homepage", "repository", "permission", "key-ring"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}

func (a accessSetup) createApp(cmd *cobra.Command, flags appFlags) error {
	ctx, say := cmd.Context(), tell(cmd)
	if flags.secret == "" {
		flags.secret = flags.app.Name
	}
	role := github.Role{App: &github.App{Credential: flags.secret, Repositories: flags.repositories, Permissions: flags.app.Permissions}}
	if err := role.Validate(); err != nil {
		return err
	}
	// Nothing may be wrong with the policy after the App is there.
	if _, err := flags.policy("1", 1, flags.ring+"/cryptoKeys/"+flags.secret+"/cryptoKeyVersions/1"); err != nil {
		return err
	}
	client, err := a.kms(ctx)
	if err != nil {
		return err
	}
	key := accesssetup.Key{KMS: client, Ring: flags.ring, Name: flags.secret, Signer: flags.signer, Poll: a.poll}
	steps, err := key.Plan(ctx)
	if err != nil {
		return err
	}
	steps = append(steps, fmt.Sprintf("Make the GitHub App %q in %s", flags.app.Name, flags.app.Organization), "Move the App's key into Cloud KMS", "Install the App on "+strings.Join(flags.repositories, ", "))
	for i, step := range steps {
		say("%d. %s", i+1, step)
	}
	if !flags.apply {
		say("Nothing was changed. Add --apply to do this.")
		return nil
	}
	job, err := key.Prepare(ctx)
	if err != nil {
		return err
	}
	service := a.github
	service.Tell = say
	made, err := service.Create(ctx, flags.app)
	if err != nil {
		return err
	}
	settings := service.Web + "/organizations/" + flags.app.Organization + "/settings/apps/" + made.Slug
	version, err := key.Import(ctx, job, made.PEM)
	if err != nil {
		return fmt.Errorf("the App is there without a key that works; delete it at %s and start again: %w", settings, err)
	}
	say("The key of the App is %s.", version)
	id := strconv.FormatInt(made.ID, 10)
	sign := func(ctx context.Context, name string, digest []byte) ([]byte, error) {
		return client.Sign(ctx, name, digest)
	}
	installation, err := service.Install(ctx, github.Installed{ClientID: id, Key: version}, made.Slug, flags.app.Organization, flags.repositories, sign)
	if err != nil {
		return fmt.Errorf("the App %s with the key %s is there, and is not installed yet; see %s: %w", id, version, settings, err)
	}
	document, err := flags.policy(id, installation, version)
	if err != nil {
		return err
	}
	_, err = cmd.OutOrStdout().Write(document)
	return err
}

// policy is the VaultPolicy of the App.
func (f appFlags) policy(app string, installation int64, version string) ([]byte, error) {
	repositories, err := json.Marshal(f.repositories)
	if err != nil {
		return nil, err
	}
	metadata := map[string]string{"name": f.secret}
	if f.namespace != "" {
		metadata["namespace"] = f.namespace
	}
	document, err := yaml.Marshal(map[string]any{
		"apiVersion": policy.APIVersion, "kind": vaultpolicy.Kind, "metadata": metadata,
		"spec": map[string]any{
			"revision": 1, "organizations": []string{strings.ToLower(f.app.Organization)}, "secrets": []string{f.secret},
			"keys": []map[string]string{{"secret": f.secret, "kms": vaultpolicy.GoogleKMS + version}},
			"operations": []map[string]any{{
				"name": "github-token", "kind": vaultpolicy.Issue,
				"github": map[string]any{"appId": app, "installationId": strconv.FormatInt(installation, 10), "permissions": f.app.Permissions},
				"policy": "@id(\"repositories\")\npermit (principal, action, resource) when { " + string(repositories) + ".contains(context.repository) };\n",
			}},
		},
	})
	if err != nil {
		return nil, err
	}
	made, err := vaultpolicy.Decode(document)
	if err != nil {
		return nil, err
	}
	return document, made.Validate()
}

// secretFlags are where a secret goes.
type secretFlags struct {
	file accesssetup.Secret
	key  string
}

func (f *secretFlags) add(cmd *cobra.Command, key string) {
	cmd.Flags().StringVar(&f.file.Path, "secret-file", "", "Kubernetes Secret that SOPS encrypts, which is made if it is not there")
	cmd.Flags().StringVar(&f.key, "secret-key", key, "Key in the Secret")
	cmd.Flags().StringVar(&f.file.Name, "secret-name", "", "Name of a new Secret")
	cmd.Flags().StringVar(&f.file.Namespace, "secret-namespace", "", "Namespace of a new Secret")
	_ = cmd.MarkFlagRequired("secret-file")
}

func (a accessSetup) githubClient() *cobra.Command {
	var app accesssetup.App
	var secret secretFlags
	cmd := &cobra.Command{
		Use: "github", Short: "Make a GitHub App for people to sign in with", Args: cobra.NoArgs,
		Long: "Makes a GitHub App without permissions for people to sign in with. GitHub has no way for a tool to make its older OAuth Apps. The access broker cannot use it: it needs OpenID Connect, which GitHub does not have for people.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := secret.file.Check(cmd.Context()); err != nil {
				return err
			}
			service := a.github
			service.Tell = tell(cmd)
			made, err := service.Create(cmd.Context(), app)
			if err != nil {
				return err
			}
			return secret.keep(cmd, accesssetup.Credentials{ID: made.ClientID, Secret: made.ClientSecret})
		},
	}
	cmd.Flags().StringVar(&app.Organization, "organization", "", "GitHub organization of the App")
	cmd.Flags().StringVar(&app.Name, "name", "", "Name that people see, which no other on GitHub may have")
	cmd.Flags().StringVar(&app.Homepage, "homepage", "", "Address of what they sign in to")
	cmd.Flags().StringSliceVar(&app.Callbacks, "callback", nil, "Address that GitHub sends them back to")
	secret.add(cmd, "GITHUB_CLIENT_SECRET")
	for _, name := range []string{"organization", "name", "homepage", "callback"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}

func (a accessSetup) googleClient() *cobra.Command {
	var client accesssetup.Client
	var secret secretFlags
	cmd := &cobra.Command{
		Use: "google", Short: "Make a Google client for people to sign in with, in a browser window that you sign in to", Args: cobra.NoArgs,
		Long: "Opens the Google Cloud console in a new Chrome window, where you sign in. It fills in the form and takes the secret from the page. If the page is not as it expects, it says what to enter. The window and its sign-in are gone afterwards.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := secret.file.Check(cmd.Context()); err != nil {
				return err
			}
			service := a.google
			service.Tell = tell(cmd)
			made, err := service.Create(cmd.Context(), client)
			if err != nil {
				return err
			}
			return secret.keep(cmd, *made)
		},
	}
	cmd.Flags().StringVar(&client.Project, "project", "", "Google Cloud project of the client")
	cmd.Flags().StringVar(&client.Name, "name", "", "Name of the client in the console")
	cmd.Flags().StringVar(&client.Redirect, "redirect", "", "Redirect URI, such as https://access.example.com/callback")
	secret.add(cmd, "GOOGLE_CLIENT_SECRET")
	for _, name := range []string{"project", "name", "redirect"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}

func (f secretFlags) keep(cmd *cobra.Command, made accesssetup.Credentials) error {
	if err := f.file.Put(cmd.Context(), f.key, made.Secret); err != nil {
		return errors.Join(fmt.Errorf("the client %s is there, and its secret was not kept: make a new one", made.ID), err)
	}
	tell(cmd)("The secret is in %s as %s.", f.file.Path, f.key)
	return printRecords(cmd, []struct {
		ClientID string `json:"clientId" pretty:"label=Client ID"`
	}{{made.ID}})
}

func (a accessSetup) signingKey() *cobra.Command {
	var secret secretFlags
	cmd := &cobra.Command{
		Use: "create", Short: "Make a key, and put it into a file that SOPS encrypts", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := secret.file.Check(cmd.Context()); err != nil {
				return err
			}
			key, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				return err
			}
			der, err := x509.MarshalPKCS8PrivateKey(key)
			if err != nil {
				return err
			}
			if err := secret.file.Put(cmd.Context(), secret.key, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))); err != nil {
				return err
			}
			tell(cmd)("The key is in %s as %s.", secret.file.Path, secret.key)
			return nil
		},
	}
	secret.add(cmd, "SIGNING_KEY")
	return cmd
}
