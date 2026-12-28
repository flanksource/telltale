package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	cloudgcp "github.com/flanksource/commons-db/cloud/gcp"

	"github.com/flanksource/telltale/internal/accesssetup"
	"github.com/flanksource/telltale/internal/calls"
	"github.com/flanksource/telltale/pkg/access/github"
	"github.com/flanksource/telltale/pkg/proxy/policy"
	vaultpolicy "github.com/flanksource/telltale/pkg/vault/policy"
)

const signingKeyBits = 2048

// accessSetup makes what a broker needs from others.
type accessSetup struct {
	github     accesssetup.GitHub
	google     accesssetup.Google
	cloudflare accesssetup.Cloudflare
	login      accesssetup.CloudflareLogin
	kms        func(ctx context.Context) (*cloudgcp.KMSClient, error)
	poll       time.Duration
}

func defaultAccessSetup(browse func(string) error) accessSetup {
	return accessSetup{
		github:     accesssetup.GitHub{Web: "https://github.com", API: "https://api.github.com", Transport: silentTransport(), Browse: browse, Poll: 5 * time.Second},
		google:     accesssetup.Google{Console: "https://console.cloud.google.com", Poll: 500 * time.Millisecond, Patience: 20 * time.Second},
		cloudflare: accesssetup.Cloudflare{Poll: 5 * time.Second},
		login:      accesssetup.CloudflareLogin{Web: "https://dash.cloudflare.com", Listen: "localhost:8878", Transport: silentTransport(), Browse: browse},
		poll:       2 * time.Second,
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
	token := &cobra.Command{Use: "cloudflare-token", Short: "Cloudflare tokens that an access gateway adds to requests"}
	token.AddCommand(a.cloudflareToken())
	for _, parent := range []*cobra.Command{app, create, key, token} {
		for _, command := range parent.Commands() {
			inTerminal(command, "acts as the person at this device")
		}
	}
	return []*cobra.Command{app, client, key, token}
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

In a terminal, it asks for what you leave out, shows what it would do, and asks whether to do it. Elsewhere it needs the flags, and only does it with --apply.

You confirm the App and choose its repositories in your browser. It ends with the VaultPolicy for the App.`,
		Example: `  telltale access github-app create
  telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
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
	return asking(cmd, askApp)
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
	unknown, err := github.CheckPermissions(flags.app.Permissions)
	if err != nil {
		return err
	}
	if len(unknown) > 0 {
		say("GitHub does not document %s, and refuses the App if there is no such permission.", strings.Join(unknown, ", "))
	}
	// Nothing may be wrong with the policy after the App is there.
	if _, err := flags.policy("1", 1, flags.ring+"/cryptoKeys/"+flags.secret+"/cryptoKeyVersions/1"); err != nil {
		return err
	}
	client, err := a.kms(ctx)
	if err != nil {
		return err
	}
	announcer := calls.New(say)
	key := accesssetup.Key{KMS: client, Ring: flags.ring, Name: flags.secret, Signer: flags.signer, Poll: a.poll, Calls: announcer}
	steps, err := key.Plan(ctx)
	if err != nil {
		return err
	}
	steps = append(steps, fmt.Sprintf("Make the GitHub App %q in %s (homepage %s, permissions %s, private, no webhook)", flags.app.Name, flags.app.Organization, flags.app.Homepage, listed(flags.app.Permissions)), "Move the App's key into Cloud KMS", "Install the App on "+strings.Join(flags.repositories, ", "))
	preview, err := manifestOf(flags.app)
	if err != nil {
		return err
	}
	say("GitHub App manifest:\n%s\n", preview)
	numbered(cmd, steps)
	if !flags.apply {
		if agreed, err := agreeToApply(cmd, "", ""); err != nil || !agreed {
			return err
		}
	}
	job, err := key.Prepare(ctx)
	if err != nil {
		return err
	}
	service := a.github
	service.Tell, service.Calls = say, announcer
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
	installation, err := service.Install(ctx, github.Installed{ClientID: id, Key: version}, made.Slug, flags.app.Organization, flags.repositories, key.Sign)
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

// manifestOf is what GitHub gets, but for the address that only a run has.
func manifestOf(app accesssetup.App) (string, error) {
	manifest, err := app.Manifest("http://127.0.0.1:<port>/callback")
	if err != nil {
		return "", err
	}
	var shown bytes.Buffer
	encoder := json.NewEncoder(&shown)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("  ", "  ")
	var fields map[string]any
	if err := json.Unmarshal(manifest, &fields); err != nil {
		return "", err
	}
	err = encoder.Encode(fields)
	return "  " + strings.TrimSpace(shown.String()), err
}

func listed(permissions map[string]string) string {
	var list []string
	for _, name := range slices.Sorted(maps.Keys(permissions)) {
		list = append(list, name+"="+permissions[name])
	}
	return strings.Join(list, ", ")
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
	yes  bool
}

func (f *secretFlags) add(cmd *cobra.Command, key string) {
	cmd.Flags().StringVar(&f.file.Path, "secret-file", "", "Kubernetes Secret that SOPS encrypts, which is made if it is not there")
	cmd.Flags().StringVar(&f.key, "secret-key", key, "Key in the Secret")
	cmd.Flags().StringVar(&f.file.Name, "secret-name", "", "Name of a new Secret")
	cmd.Flags().StringVar(&f.file.Namespace, "secret-namespace", "", "Namespace of a new Secret")
	cmd.Flags().BoolVar(&f.yes, "yes", false, "Make it without asking in a terminal. Elsewhere nothing is asked")
	_ = cmd.MarkFlagRequired("secret-file")
}

func (a accessSetup) githubClient() *cobra.Command {
	var app accesssetup.App
	var secret secretFlags
	cmd := &cobra.Command{
		Use: "github", Short: "Make a GitHub App for people to sign in with", Args: cobra.NoArgs,
		Long: "Makes a GitHub App without permissions for people to sign in with. GitHub has no way for a tool to make its older OAuth Apps. The access broker cannot use it: it needs OpenID Connect, which GitHub does not have for people.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			announcer := secret.telling(cmd)
			if err := secret.file.Check(cmd.Context()); err != nil {
				return err
			}
			service := a.github
			service.Tell, service.Calls = tell(cmd), announcer
			step, err := secret.step()
			if err != nil {
				return err
			}
			preview, err := manifestOf(app)
			if err != nil {
				return err
			}
			tell(cmd)("GitHub App manifest:\n%s\n", preview)
			if err := create(cmd, secret.yes, fmt.Sprintf("Make the GitHub App %q in %s, which you confirm in your browser", app.Name, app.Organization), step); err != nil {
				return err
			}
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
	return asking(cmd, secret.askGitHubClient)
}

func (a accessSetup) googleClient() *cobra.Command {
	var client accesssetup.Client
	var secret secretFlags
	cmd := &cobra.Command{
		Use: "google", Short: "Make a Google client for people to sign in with, in a browser window that you sign in to", Args: cobra.NoArgs,
		Long: "Opens the Google Cloud console in a new Chrome window, where you sign in. It fills in the form and takes the secret from the page. If the page is not as it expects, it says what to enter. The window and its sign-in are gone afterwards.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			announcer := secret.telling(cmd)
			if err := secret.file.Check(cmd.Context()); err != nil {
				return err
			}
			service := a.google
			service.Tell, service.Calls = tell(cmd), announcer
			step, err := secret.step()
			if err != nil {
				return err
			}
			if err := create(cmd, secret.yes, fmt.Sprintf("Make the OAuth client %q in the Google Cloud project %s, in a Chrome window where you sign in (type Web application, redirect URI %s)", client.Name, client.Project, client.Redirect), step); err != nil {
				return err
			}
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
	return asking(cmd, secret.askGoogleClient)
}

// step says what becomes of the file.
func (f secretFlags) step() (string, error) {
	if !f.file.Exists() {
		return fmt.Sprintf("Make %s with SOPS: the Kubernetes Secret %s/%s, with the secret as %s", f.file.Path, f.file.Namespace, f.file.Name, f.key), nil
	}
	there, err := f.file.Has(f.key)
	if there {
		return fmt.Sprintf("Replace %s in %s with SOPS. The one that is there now is lost", f.key, f.file.Path), err
	}
	return fmt.Sprintf("Add the secret to %s with SOPS, as %s", f.file.Path, f.key), err
}

// telling says how the file is written.
func (f *secretFlags) telling(cmd *cobra.Command) *calls.Announcer {
	f.file.Calls = calls.New(tell(cmd))
	return f.file.Calls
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
			secret.telling(cmd)
			if err := secret.file.Check(cmd.Context()); err != nil {
				return err
			}
			step, err := secret.step()
			if err != nil {
				return err
			}
			if err := create(cmd, secret.yes, fmt.Sprintf("Make an RSA key of %d bits on this computer, in the format PKCS #8", signingKeyBits), step); err != nil {
				return err
			}
			tell(cmd)("→ Make an RSA key of %d bits on this computer", signingKeyBits)
			key, err := rsa.GenerateKey(rand.Reader, signingKeyBits)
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
	return asking(cmd, secret.askSigningKey)
}

// cloudflareClient is Flanksource's, which only members of its account can sign in
// through. It is public, and has no secret.
const cloudflareClient = "ad5fac0336fcf22088ace7dfa8b2bf49"

func (a accessSetup) cloudflareToken() *cobra.Command {
	var token accesssetup.Token
	var permissions []string
	var client string
	var days int
	var apply bool
	cmd := &cobra.Command{
		Use: "create", Short: "Make a Cloudflare token, and put it into Secrets Store without showing it", Args: cobra.NoArgs,
		Long: `Makes an API token that belongs to the account, tries it, and puts it into Cloudflare's Secrets Store, where the access gateway reads it. Nobody sees the token. If it cannot be stored, it is deleted again. A secret of that name gets the new token as its value, and the old token goes on working until you revoke it.

You sign in to Cloudflare in your browser, as a Super Administrator or with the role API Token Provisioning. The login asks for the permissions of the new token and those to make and store it, since Cloudflare gives a token no more than its maker has. It ends with the command, and is not kept. Without a browser, set CLOUDFLARE_API_TOKEN to a token with "Account API Tokens Write", "Secrets Store Write" and the permissions of the new token.

The login goes through an OAuth client of your account, which has to have each scope that is asked for. Without --apply, the command only shows what it would do.`,
		Example: `  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef --zone fedcba9876543210fedcba9876543210 \
    --permission "DNS Write" --name access-gateway-dns \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-dns --apply

  # For a role that deploys Workers with routes in one zone
  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef --zone fedcba9876543210fedcba9876543210 \
    --permission "Workers Scripts Write" --permission "Workers Routes Write" --name access-gateway-workers \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-workers --apply`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if days < 1 {
				return fmt.Errorf("--days is %d, and must be 1 or more", days)
			}
			token.Permissions = nil
			for _, text := range permissions {
				permission, err := accesssetup.ParsePermission(text)
				if err != nil {
					return err
				}
				token.Permissions = append(token.Permissions, permission)
			}
			say := tell(cmd)
			token.Expires = time.Now().AddDate(0, 0, days).UTC().Truncate(time.Second)
			// With its date, the old and the new one can be told apart.
			token.Name += " " + token.Expires.Format(time.DateOnly)
			setup, steps := strings.TrimSpace(os.Getenv("CLOUDFLARE_API_TOKEN")), token.Plan()
			if setup == "" {
				steps = append([]string{"Sign in to Cloudflare in your browser, for " + strings.Join(token.Scopes(), ", ")}, steps...)
			}
			for i, step := range steps {
				say("%d. %s", i+1, step)
			}
			if !apply {
				say("Nothing was changed. Add --apply to do this.")
				return nil
			}
			if setup == "" {
				login := a.login
				login.Tell = say
				got, end, err := login.SignIn(cmd.Context(), client, token.Scopes())
				if err != nil {
					return err
				}
				defer end()
				setup = got
			}
			if err := a.cloudflare.Create(cmd.Context(), setup, token); err != nil {
				return err
			}
			say("The token %q is stored as %s.", token.Name, token.Secret)
			return nil
		},
	}
	cmd.Flags().StringVar(&token.Account, "account", "", "ID of the Cloudflare account")
	cmd.Flags().StringVar(&token.Zone, "zone", "", "ID of the only zone that permissions such as \"DNS Write\" are for, which need one")
	cmd.Flags().StringArrayVar(&permissions, "permission", nil, "Permission of the token by its name in Cloudflare, such as \"DNS Write\", or <name>=<scope> if the scope of the login has another name")
	cmd.Flags().StringVar(&client, "client-id", cloudflareClient, "OAuth client of your Cloudflare account that you sign in through, whose redirect URL is http://localhost:8878/callback")
	cmd.Flags().StringVar(&token.Name, "name", "", "Name of the token in Cloudflare, which gets its last day added")
	cmd.Flags().StringVar(&token.Store, "store", "", "ID of the Secrets Store")
	cmd.Flags().StringVar(&token.Secret, "secret", "", "Name of the secret in the store")
	cmd.Flags().IntVar(&days, "days", 365, "How many days the token lasts")
	cmd.Flags().BoolVar(&apply, "apply", false, "Make the changes, and not only show them")
	for _, name := range []string{"account", "permission", "name", "store", "secret"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
