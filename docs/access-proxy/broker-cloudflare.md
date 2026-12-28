---
description: Deploy an access broker as a Cloudflare Worker, with its database, secrets and policies.
---

# Run a broker on Cloudflare

This guide deploys an access broker as a Worker in your own Cloudflare account. Read [Run a broker](/access-proxy/broker) first for what a broker is and who should run it. To try one from beginning to end, follow the [tutorial](/tutorials/first-broker).

You need:

- A Cloudflare account with the Workers Paid plan. Each request starts the broker's program, and the 10 ms of processor time that the Free plan allows is likely too little for that.
- A domain in that account, for an address such as `https://access.example.com`. A `workers.dev` address works too, but not together with an [access gateway](/access-proxy/gateway) in the same account.
- Node.js, for [Wrangler](https://developers.cloudflare.com/workers/wrangler/).
- A [sign-in client and a signing key](/access-proxy/broker#what-every-broker-needs).

Give the broker a Cloudflare account of its own if you can. It should share nothing with the other gateways.

## Download a release

Set `VERSION` to a [release](https://github.com/flanksource/telltale/releases), v0.0.43 or later. Then download the broker's files into `dist`, and check them:

```sh
mkdir -p dist
cd dist
for file in access.js access.wasm access.sql SHA256SUMS; do
  curl -fsSLO "https://github.com/flanksource/telltale/releases/download/$VERSION/$file"
done
grep -E ' access\.(js|wasm|sql)$' SHA256SUMS | shasum -a 256 -c -
cd ..
```

## Add your policies

Put every [`AccessPolicy`](/access-policies) into `dist/policies.yaml`, separated by `---`. The file is part of the deployment and not in the database, so a policy changes only with a reviewed deployment. Check it each time:

```sh
telltale access policies validate dist/policies.yaml
```

The broker doesn't start with a policy that this refuses. It also doesn't start while a role with the access `install` needs a setting that is missing, such as a cluster that isn't in `CLUSTERS`.

## Make the database

```sh
npx wrangler d1 create access-broker
```

The command prints the database's ID, which goes into the configuration below.

## Configure the Worker

Save this as `wrangler.toml` beside `dist`, with your own address, client ID, administrator and database ID:

```toml
name = "access-broker"
main = "dist/access.js"
compatibility_date = "2026-07-01"
no_bundle = true
workers_dev = false
preview_urls = false
routes = [{ pattern = "access.example.com", custom_domain = true }]

[[rules]]
type = "CompiledWasm"
globs = ["access.wasm"]
fallthrough = false

[[rules]]
type = "Text"
globs = ["policies.yaml"]
fallthrough = false

[[d1_databases]]
binding = "DB"
database_name = "access-broker"
database_id = "11111111-2222-4333-8444-555555555555"

[vars]
SIGN_IN = '''
{
  "address": "https://access.example.com",
  "provider": {
    "name": "google",
    "issuer": "https://accounts.google.com",
    "client_id": "1234.apps.googleusercontent.com",
    "secret": "GOOGLE_CLIENT_SECRET",
    "require": {"hd": "example.com"}
  }
}
'''
ADMINISTRATORS = '[{"provider": "google", "claims": {"email": "ada@example.com"}}]'

[[secrets_store_secrets]]
binding = "SIGNING_KEY"
store_id = "fedcba9876543210fedcba9876543210"
secret_name = "access-signing-key"

[[secrets_store_secrets]]
binding = "GOOGLE_CLIENT_SECRET"
store_id = "fedcba9876543210fedcba9876543210"
secret_name = "access-google-client-secret"

[[ratelimits]]
name = "RATE_LIMIT"
namespace_id = "2002"
simple = { limit = 40, period = 10 }

[observability]
enabled = true
```

Add both secrets to [Secrets Store](https://developers.cloudflare.com/secrets-store/) under those names. `secret` in `SIGN_IN` is the name of a binding, and never the secret itself.

The Worker's own secrets work too. Leave the `secrets_store_secrets` tables out, deploy, and then run `npx wrangler secret put SIGNING_KEY < signing-key.pem`.

`telltale access signing-key create` and `telltale access oauth-client create google` put what they make into a [SOPS file](/access-proxy/broker#prepare-a-sops-file), and not into Cloudflare. If you keep such a file anyway, pass a secret on from it, so that it is never on your disk in the clear:

```sh
sops decrypt --extract '["stringData"]["SIGNING_KEY"]' secrets.enc.yaml | npx wrangler secret put SIGNING_KEY
```

## Deploy

```sh
npx wrangler d1 execute access-broker --remote --file dist/access.sql
npx wrangler deploy
curl https://access.example.com/health
```

`access.sql` adds the tables that aren't there yet, so you can run it again at any time. `{"ok":true}` says that the broker can start. For anything else, read the reason with `npx wrangler tail`.

Then sign in:

```sh
telltale access login --broker https://access.example.com
telltale access list
```

## Settings

Each of these is a binding of the Worker. The ones that hold JSON are text.

| Binding | Contents |
| --- | --- |
| `DB` | Required. The D1 database |
| `SIGN_IN` | For people, set the broker's `address`, the `provider` and its `require` claims. For workloads alone, omit this binding and the client secret |
| `BROKER_ADDRESS` | Without `SIGN_IN`, set this to the broker's HTTPS address and list at least one trusted issuer in `ISSUERS` |
| `ADMINISTRATORS` | Required. A list of who can change the policies or deploy the Worker, each as in `spec.principals` of a policy. They can [see and end anybody's grant](/access-proxy/broker#see-and-end-what-people-have) |
| `SIGNING_KEY` | Required. A secret with the [signing key](/access-proxy/broker#make-a-signing-key) |
| `OTHER_SIGNING_KEY` | A second key to publish, while one [replaces the other](/access-proxy/broker#replace-the-signing-key) |
| `ISSUERS` | [Who signs the tokens of workloads](/access-proxy/broker#say-who-signs-for-workloads) |
| `CLUSTERS` | Needed by `kubernetes` roles. Where each cluster is, by its name in the policies |
| `GITHUB_APPS` | Needed by `github.app` roles. The [GitHub Apps](/access-proxy/github#trust-the-broker), by the name that roles give as `credential` |
| `GCP_PROVIDER` | Needed by `gcp.serviceAccount` roles. The [provider that trusts the broker](/access-proxy/gcp#trust-the-broker) |
| `GOOGLE_GROUPS` | Needed by policies that name Google groups. The [service account that reads them](/access-proxy/gcp#look-up-peoples-groups), and the provider that trusts the broker |
| `GATEWAY` | Needed by roles with the access `remote-proxy`. The address of the [access gateway](/access-proxy/gateway) |
| `TRANSFORMS` | Needed by policies with a `transform`. A [service binding](#run-transforms) |
| `RATE_LIMIT` | A [rate limit](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/) for each address. Without one, anybody can keep starting the program |

This is what the optional ones look like under `[vars]`:

```toml
ISSUERS = '''
[{"name": "github-actions", "issuer": "https://token.actions.githubusercontent.com",
  "audience": "https://access.example.com", "require": {"repository_owner_id": "1234567"}}]
'''
CLUSTERS = '{"staging": {"server": "https://staging.example.com:6443"}}'
GITHUB_APPS = '{"review-app": {"client_id": "Iv1.example", "installation_id": 12345, "key": "REVIEW_APP_KEY"}}'
GCP_PROVIDER = "projects/123456789012/locations/global/workloadIdentityPools/telltale/providers/broker"
GOOGLE_GROUPS = '''
{"account": "group-reader@example-prod.iam.gserviceaccount.com",
 "provider": "projects/123456789012/locations/global/workloadIdentityPools/telltale/providers/broker"}
'''
GATEWAY = "https://access-gateway.example.com"
```

- In `CLUSTERS`, add `ca` with the certificate authority in PEM if the cluster's certificate isn't a public one.
- In `GITHUB_APPS`, `key` names the binding of the App's private key, in the PEM file that GitHub gives you. `telltale access github-app create` doesn't work for a broker on Cloudflare: it puts the key into Google Cloud KMS, where a Worker can't use it and nobody can read it.
- In place of a binding, `secret` and `key` can be a reference to 1Password, such as `op://access/google/client-secret`. This needs the Worker that [reads 1Password](/mcp-gateway), bound as `ONEPASSWORD`.

## Run transforms

Policies with a `transform` need a second Worker, which evaluates the expressions. The broker doesn't start until they compile there. Download `transform.js` and `transform.wasm` from the same release into a folder of their own, and deploy them with this `wrangler.toml` beside them:

```toml
name = "telltale-transform"
main = "transform.js"
compatibility_date = "2026-07-01"
no_bundle = true
workers_dev = false
preview_urls = false

[[rules]]
type = "CompiledWasm"
globs = ["transform.wasm"]
fallthrough = false
```

Then bind it in the broker's `wrangler.toml`:

```toml
[[services]]
binding = "TRANSFORMS"
service = "telltale-transform"
entrypoint = "Transforms"
```

It has no variables, secrets or address, and never sees a credential.

## Change a policy

Change `dist/policies.yaml`, run `telltale access policies validate`, and deploy. If you have an [access gateway](/access-proxy/gateway), deploy it with the same file right after.

## Read the record

```sh
npx wrangler d1 execute access-broker --remote --command "SELECT datetime(e.at, 'unixepoch') AS time, e.event, e.subject, g.role, g.reason FROM access_events e JOIN access_grants g ON g.id = e.grant_id ORDER BY e.id"
```

[Run a broker](/access-proxy/broker#read-the-record) describes the tables. Whoever can run this can also write to the database.

## Back it up

D1's [Time Travel](https://developers.cloudflare.com/d1/reference/time-travel/) can take a database back to an earlier minute, for a limited number of days. Keep the record for longer, or outside the account, with an export:

```sh
npx wrangler d1 export access-broker --remote --output access-broker.sql
```

An export holds people's emails and their reasons, and hashes of their sign-ins. It holds no token. D1 answers no other requests while it exports, so choose a quiet time.

## Upgrade

1. Download the new release into `dist`, and keep your `policies.yaml`.
2. Run `access.sql` again. The broker needs every table that is in it.
3. Deploy, and look at `/health`.

To go back, deploy the files of the older release.

## When something fails

| What you see | What to do |
| --- | --- |
| `/health` answers 500 | The log has the reason after `the gateway cannot start:`, such as a variable that isn't set or a policy that doesn't hold |
| Google shows `redirect_uri_mismatch` | Set the client's redirect URI to the broker's address and `/callback` |
| "Your sign-in was not accepted" | You chose an account that `require` doesn't allow, or the client secret is wrong. The log says which |
| `telltale access list` is empty | No policy names you. Compare `provider` with the `name` in `SIGN_IN`. A group needs `GOOGLE_GROUPS` |
| 429 | Too many requests from one address. Wait 10 seconds |
