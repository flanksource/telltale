package cli

// accessExamples are the examples of each command by its whole name, for its help and
// the reference on the website. A test runs their flags and arguments past the commands.
var accessExamples = map[string]string{
	"access": `
  # Sign in, see what you can have, and ask for a role
  telltale access login --broker https://access.example.com
  telltale access list
  telltale access request inventory-cli --duration 30m --reason "OPS-417"

  # Run one command with it, and give it back
  telltale access exec inventory-cli -- aws ec2 describe-instances
  telltale access revoke inventory-cli
`,
	"access login": `
  # The first time, name the broker
  telltale access login --broker https://access.example.com

  # After that, the last one is used
  telltale access login
`,
	"access list": `
  telltale access list

  # For a script
  telltale access list --format json
`,
	"access types": `
  # What a role can open, and the variables that a command gets for it
  telltale access types

  telltale access types --format markdown
`,
	"access request": `
  # One role, for 20 minutes
  telltale access request inspect-orders --duration 20m --reason "Trace order 1042"

  # Several, each as a grant of its own
  telltale access request inspect-orders inventory-cli --duration 1h --reason "OPS-417"

  # Choose how it reaches your tools
  telltale access request inventory-cli --access install --duration 15m --reason "OPS-417"
`,
	"access exec": `
  # Ask for the role first
  telltale access request inventory-cli --duration 30m --reason "OPS-417"
  telltale access exec inventory-cli -- aws ec2 describe-instances

  # Two roles at once
  telltale access exec inspect-orders inventory-cli -- ./compare.sh

  # Through the access gateway, which keeps the API key
  telltale access exec writing-assistant -- claude

  # A credential that has no variable of its own
  telltale access exec release-token --variable RELEASE_TOKEN -- ./release.sh
  telltale access exec release-token inventory-cli --variable release-token=RELEASE_TOKEN -- ./release.sh
`,
	"access env": `
  # For this shell and all that it starts
  eval "$(telltale access env inventory-cli)"
  aws ec2 describe-instances

  # A credential that has no variable of its own
  eval "$(telltale access env release-token --variable RELEASE_TOKEN)"
`,
	"access status": `
  telltale access status

  # For administrators: a person's, with the IDs of their devices, and everybody's
  telltale access status --person ada@example.com
  telltale access status --all --format json
`,
	"access revoke": `
  # End all that you have of a role
  telltale access revoke inspect-orders

  # End one grant or request, by its ID in telltale access status
  telltale access revoke --grant 7f3c2a

  # For administrators: end all that a person has, on every device
  telltale access revoke --person ada@example.com

  # For administrators: end what is on a lost laptop
  telltale access revoke --person ada@example.com --device 4b1d90
`,
	"access github-actions": `
  # The action flanksource/telltale/actions/access downloads telltale and does this for you:
  #   permissions: {id-token: write}
  #   steps:
  #     - uses: flanksource/telltale/actions/access@v0.0.54
  #       with: {broker: "https://access.example.com", roles: migrate-database}

  # In a step of your own. Later steps have the variables, masked in the log
  telltale access github-actions migrate-database --broker https://access.example.com

  # Several roles, for longer, and a variable for one that has none of its own
  telltale access github-actions dns-read release-token --broker https://access.example.com \
    --duration 30m --reason "Release 1.4" --variable release-token=RELEASE_TOKEN

  # In a last step with if: always()
  telltale access github-actions --release --broker https://access.example.com
`,
	"access policies": `
  # Write the IDs of GitHub names, then check the policies and see what they give
  telltale access policies pin broker.yaml policies/
  telltale access policies validate policies/
  telltale access policies explain policies/
`,
	"access policies pin": `
  # Before, in policies/deploy.yaml:
  #   principals:
  #     - provider: github-actions
  #       claims:
  #         repository: acme/shop
  telltale access policies pin policies/deploy.yaml
  # After:
  #         repository: acme/shop
  #         repository_id: "1234567"

  # The broker's settings, a directory of policies, a Worker's settings and Cedar rules
  telltale access policies pin broker.yaml policies/ wrangler.toml policy.cedar

  # In CI: fail if an ID is missing, or a name is something else now
  telltale access policies pin --check .

  # A repository was made again under its name, and you know why
  telltale access policies pin --update policies/deploy.yaml

  # With a token that can see private repositories
  GH_TOKEN="$(gh auth token)" telltale access policies pin policies/
`,
	"access policies validate": `
  # A file, or all in a directory
  telltale access policies validate policies/deploy.yaml
  telltale access policies validate policies/
`,
	"access policies explain": `
  # Who can have what, how it reaches their tools, and which rules do not reach it
  telltale access policies explain policies/

  telltale access policies explain policies/deploy.yaml --format json
`,
	"access policies crd": `
  telltale access policies crd > accesspolicies.yaml

  # Into the cluster that kubectl uses
  telltale access policies crd | kubectl apply --server-side -f -
`,
	"access serve": `
  # As the operator runs it. An AccessBroker is the easier way
  telltale access serve --listen :8080 --database /data/access.db --secrets /secrets --namespace telltale-access
`,
	"access operator": `
  # For every namespace, with brokers of the operator's own release
  telltale access operator --image ghcr.io/flanksource/telltale:v0.0.54

  # For one namespace
  telltale access operator --image ghcr.io/flanksource/telltale:v0.0.54 --namespace telltale-access
`,
	"access github-app": `
  # Only shows what it would do. Add --apply to do it
  telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
    --repository storefront --permission administration=write \
    --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale-access
`,
	"access github-app create": `
  # Only shows what it would do
  telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
    --repository storefront --permission administration=write --permission metadata=read \
    --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale-access

  # Does it, lets the broker sign with the key, and keeps the VaultPolicy that it prints
  telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
    --repository storefront --repository warehouse --permission administration=write --permission metadata=read \
    --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale-access \
    --signer serviceAccount:broker@acme-prod.iam.gserviceaccount.com --namespace telltale-access \
    --apply > policies/acme-runners.yaml
`,
	"access oauth-client": `
  telltale access oauth-client create google --project acme-prod --name "Access broker" \
    --redirect https://access.example.com/callback --secret-file secrets.enc.yaml
`,
	"access oauth-client create": `
  telltale access oauth-client create google --project acme-prod --name "Access broker" \
    --redirect https://access.example.com/callback --secret-file secrets.enc.yaml
`,
	"access oauth-client create google": `
  # Into a new Secret, encrypted by the rules of .sops.yaml
  telltale access oauth-client create google --project acme-prod --name "Access broker" \
    --redirect https://access.example.com/callback \
    --secret-file secrets.enc.yaml --secret-name telltale-access --secret-namespace telltale-access

  # Into a Secret that is there, under a key of your own
  telltale access oauth-client create google --project acme-prod --name "Access broker" \
    --redirect https://access.example.com/callback --secret-file secrets.enc.yaml --secret-key SIGN_IN_SECRET
`,
	"access oauth-client create github": `
  # Into a new Secret, encrypted by the rules of .sops.yaml
  telltale access oauth-client create github --organization acme --name "Acme sign-in" \
    --homepage https://app.example.com --callback https://app.example.com/callback \
    --secret-file secrets.enc.yaml --secret-name app --secret-namespace app
`,
	"access signing-key": `
  telltale access signing-key create --secret-file secrets.enc.yaml
`,
	"access signing-key create": `
  # Into a new Secret, encrypted by the rules of .sops.yaml
  telltale access signing-key create --secret-file secrets.enc.yaml \
    --secret-name telltale-access --secret-namespace telltale-access

  # Into a Secret that is there. An old key under SIGNING_KEY is replaced
  telltale access signing-key create --secret-file secrets.enc.yaml
`,
	"access cloudflare-token": `
  # Only shows what it would do. Add --apply to do it
  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef \
    --permission "DNS Write" --name access-gateway-dns \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-dns
`,
	"access cloudflare-token create": `
  # Only shows what it would do
  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef \
    --zone fedcba9876543210fedcba9876543210 --permission "DNS Write" --name access-gateway-dns \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-dns

  # Does it, and asks for the setup token
  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef \
    --zone fedcba9876543210fedcba9876543210 --permission "DNS Write" --name access-gateway-dns \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-dns --apply

  # For the whole account, with two permissions, for 90 days
  telltale access cloudflare-token create --account 0123456789abcdef0123456789abcdef \
    --permission "Workers Scripts Write" --permission "D1 Write" --name access-gateway-workers --days 90 \
    --store 00112233445566778899aabbccddeeff --secret access-gateway-cloudflare-workers --apply
`,
}
