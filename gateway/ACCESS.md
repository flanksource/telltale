# Access broker

A Worker that decides who gets access, and for how long. People sign in with Google from [`telltale access login`](../docs/access-proxy/setup.md), and workloads send the token that their platform signed. The broker checks each request against its [access policies](../docs/access-policies.md) and records every step.

It has no passkeys yet, so a role with the approval `self-2fa` or `two-man` stays requested until it expires after 30 minutes. For grants with the access `install`, it makes credentials for `aws`, `kubernetes`, `github.app`, `gcp.serviceAccount` and `oidc` roles. For `remote-proxy`, it signs tokens for the [access gateway](#the-access-gateway), which opens `anthropic`, `openai`, `cloudflare`, `mcp` and `http` roles. Other targets and ways of access are granted, but nothing can be opened with the grant.

:warning: Whoever can deploy this Worker, or change its variables and secrets, can give themselves any role. Run it in a Cloudflare account of its own, with few administrators and an alert on every deployment. It should share nothing with the other gateways.

## Deploying

A release holds `access.js`, `access.wasm` and `access.sql`, and for transforms `transform.js` and `transform.wasm`. Deploy `access.js` without bundling, with `access.wasm` and your `policies.yaml` beside it as modules. Run `access.sql` in the database first. It adds the tables that are not there yet.

`policies.yaml` has every `AccessPolicy`, separated by `---`. It is part of the deployment and not in the database, so that a policy changes only with a reviewed deployment. The broker does not start with a policy that `telltale access policies validate` refuses.

| Binding | Contents |
| --- | --- |
| `DB` | The D1 database with the grants, their record and the sign-ins |
| `SIGN_IN` | Who people sign in with, as for the [MCP gateway](MCP.md#deploying). Here `require` must say whose people, such as `{"hd": "example.com"}` |
| `ADMINISTRATORS` | A JSON list of who can change the policies or deploy the Worker, each as in `spec.principals` of a policy. They can [see and revoke anybody's grant](#revoking), and cannot confirm a privileged role for themselves without an approver |
| `SIGNING_KEY` | A secret: the RSA key that signs for clouds and clusters, in PKCS #8 |
| `OTHER_SIGNING_KEY` | Optional. A second key to publish, while one [replaces the other](#replacing-the-signing-key) |
| `CLUSTERS` | Needed by `kubernetes` roles with the access `install`. Where each cluster is, by its name in the policies |
| `GITHUB_APPS` | Needed by `github.app` roles with the access `install`. The [GitHub Apps](../docs/access-proxy/github.md#trust-the-broker) by the name that roles give as `credential`. `key` names the secret with the App's private key: a binding, or an `op://` reference |
| `GCP_PROVIDER` | Needed by `gcp.serviceAccount` roles with the access `install`. The [provider that trusts the broker](../docs/access-proxy/gcp.md#trust-the-broker) |
| `GATEWAY` | Needed by roles with the access `remote-proxy`. The address of the [access gateway](#the-access-gateway) |
| `GOOGLE_GROUPS` | Needed by policies that name Google groups. The [service account that reads them](../docs/access-proxy/gcp.md#look-up-peoples-groups), and the provider that trusts the broker |
| `ISSUERS` | Optional. Who signs the tokens of workloads, as for the MCP gateway. The `audience` is the broker's address |
| `TRANSFORMS` | Needed by policies with transforms. The broker does not start until they compile there. A service binding to the Worker with `transform.js`, with the entrypoint `Transforms` |
| `RATE_LIMIT` | Optional. A [rate limit](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/) for each address |

```json
{
  "SIGN_IN": {
    "address": "https://access.example.com",
    "provider": {
      "name": "google",
      "issuer": "https://accounts.google.com",
      "client_id": "1234.apps.googleusercontent.com",
      "secret": "GOOGLE_CLIENT_SECRET",
      "require": {"hd": "example.com"}
    }
  },
  "ADMINISTRATORS": [{"provider": "google", "claims": {"email": "ada@example.com"}}],
  "CLUSTERS": {
    "staging": {"server": "https://staging.example.com:6443", "ca": "-----BEGIN CERTIFICATE-----\n…"}
  },
  "GITHUB_APPS": {
    "review-app": {"client_id": "Iv1.example", "installation_id": 12345, "key": "REVIEW_APP_KEY"}
  },
  "GCP_PROVIDER": "projects/123456789012/locations/global/workloadIdentityPools/telltale/providers/broker",
  "GATEWAY": "https://access-gateway.example.com",
  "GOOGLE_GROUPS": {
    "account": "group-reader@example-prod.iam.gserviceaccount.com",
    "provider": "projects/123456789012/locations/global/workloadIdentityPools/telltale/providers/broker"
  }
}
```

The redirect URI of the Google client is `https://access.example.com/callback`.

Leave `ca` out if the certificate of the cluster is a public one. Make a signing key with `openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048`, and keep it in the Secrets Store alone.

`GET /health` answers 200 once the policies hold, their transforms compile, the tables are there and the sign-in provider can be reached.

Run `access.sql` again when you deploy a new release: the broker needs every table that is in it.

The broker does not start while a policy has a role with `install` that these bindings cannot open.

## Run it on Kubernetes

`telltale access serve` is the same broker as a server of its own, in the image `ghcr.io/flanksource/telltale`. An [operator](#use-the-operator) can run it for you. To do so yourself, run one replica, behind something that ends TLS for the address in `SIGN_IN`.

| Worker | Kubernetes |
| --- | --- |
| `policies.yaml` | The `AccessPolicy` resources of its namespace, taken up as they change |
| `DB` | A SQLite file on a volume, `--database` |
| Variables | Environment variables with the same names |
| Secrets | A file for each in `--secrets`, such as a mounted Secret. There is no 1Password |
| `GITHUB_APPS` | `VaultPolicy` resources with [`spec.keys`](../docs/vault.md#keep-a-key-in-a-cloud-key-service) |
| `TRANSFORMS` | Not needed |
| `RATE_LIMIT` | Up to what is in front of it |

Apply the CRDs from `telltale access policies crd` and `telltale vault policy crd` first. The broker needs to `get`, `list` and `watch` `accesspolicies` and `vaultpolicies` in its namespace, and to `update` their `status`. To use a key, its Google service account needs `cloudkms.cryptoKeyVersions.useToSign` on that key.

A policy that does not hold grants nothing until it is fixed, and `kubectl get accesspolicies` says why. Where two have a role or a secret of the same name, the older one keeps it.

### Make its keys and clients

These commands run on your own machine, and you confirm each in your browser. They need [SOPS](https://getsops.io) with a `.sops.yaml` that covers the file, and for Cloud KMS `gcloud auth application-default login`.

```sh
telltale access signing-key create --secret-file secrets.enc.yaml --secret-name telltale-access --secret-namespace telltale-access

telltale access oauth-client create google --project acme-prod --name "Access broker" \
  --redirect https://access.example.com/callback --secret-file secrets.enc.yaml

telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
  --repository storefront --permission administration=write --permission metadata=read \
  --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale-access > build-runners.yaml
```

- `github-app create` shows its steps, and does them with `--apply`. It moves the App's key into an HSM, where nobody can read it again, and prints the `VaultPolicy`. If the key is ever lost, delete the App and make it again.
- `oauth-client create google` opens a Chrome window, where you sign in to Google. It fills in the form, since Google has no API for this. Google may change the page, or refuse the sign-in in a window that a tool controls. Then make the client yourself, and add its secret with `sops`.

### Health

`GET /health` needs the sign-in provider too. Use it to see whether a new broker can start, and not to restart one that runs: workloads do not need the provider.

:warning: Whoever can change these resources, or run a pod with the broker's service account, can give themselves any role. Let only your deployment tool change them.

### Use the operator

`telltale access operator` runs a broker for each `AccessBroker` resource. It makes the Deployment, volume, service account, role and Service, and also a Gateway and an HTTPRoute if the resource has a `route`.

1. Apply `accessbrokers`, `accesspolicies` and `vaultpolicies` from [`crds/`](../crds) of the release.
2. Put the release into [`operator.yaml`](../examples/access-operator/operator.yaml), in both places, and apply it. The brokers run the image in `--image`, so upgrading the operator upgrades them too.
3. Create the Secret that `spec.secretName` names, with `SIGNING_KEY` and the client secret.
4. Change [`broker.yaml`](../examples/access-operator/broker.yaml) and apply it. `kubectl get accessbrokers` says whether the broker runs, and why not.

| Field | Contents |
| --- | --- |
| `address`, `signIn` | `SIGN_IN`. `signIn.clientSecret` is the name of a key in the Secret, and not the secret |
| `administrators`, `issuers`, `clusters`, `googleGroups` | The variables with those names |
| `gcpProvider`, `accessGateway` | `GCP_PROVIDER`, `GATEWAY` |
| `secretName` | The Secret with a key for each secret |
| `storage` | `size` (1Gi by default) and `className` of the volume |
| `serviceAccount.annotations` | What makes the service account one of a cloud. It has the name of the resource |
| `route` | `gatewayClassName`, and `annotations` for the Gateway. Its certificate is in the Secret `<name>-tls`, which cert-manager can make |

- **A resource that does not hold changes nothing.** The broker goes on with the settings that it had.
- **The volume stays when the resource is removed**, with the record of the grants. A broker that is made again by the same name uses it. Delete it yourself if you are sure.
- **Restart the broker after you change `SIGNING_KEY`**: `kubectl rollout restart deployment/<name>`.
- **The operator cannot read Secrets.** But whoever can change an `AccessBroker` decides who its administrators are, and which Secret of the namespace it has. Protect it as you do the policies, and keep other Secrets out of the namespace.
- Without `--namespace` it looks after every namespace, and needs the rules of `operator.yaml` in a ClusterRole.

## The access gateway

A second Worker, which holds the secrets that the broker must not have. It trusts the broker's tokens alone. For each request at `/<role>/…` it checks that the token is for this role, that the role covers the request, and that the [rules](../docs/access-proxy/rules.md#proxy-request-actions) of the policy and the role allow it. Then it adds the secret.

A release holds `access-gateway.js` and `access-gateway.wasm`. Deploy them as you do the broker, with the same `policies.yaml`. The gateway needs no database.

| Binding | Contents |
| --- | --- |
| `BROKER` | The address of the broker, as in its `SIGN_IN` |
| `GATEWAY` | The gateway's own address, the same as the broker's `GATEWAY` |
| `CREDENTIALS` | Each credential by its name in the policies, as for the [MCP gateway](MCP.md#deploying): the only `origin` it may go to, the binding that holds the `secret`, and a `header` where it is not a bearer token. A key for Anthropic goes in `X-Api-Key` by itself |
| `TRANSFORMS` | Needed by policies with transforms on requests. The same binding as the broker's |
| `RATE_LIMIT` | Optional, as for the broker |

```json
{
  "BROKER": "https://access.example.com",
  "GATEWAY": "https://access-gateway.example.com",
  "CREDENTIALS": {
    "writing-key": {"origin": "https://api.anthropic.com", "secret": "ANTHROPIC_KEY"},
    "billing": {"origin": "https://billing.example.com", "secret": "BILLING_KEY", "header": "X-Billing-Key"}
  }
}
```

- **Deploy the broker and the gateway together** when a policy changes. The gateway refuses a token for a role that is another there, until both have the same policies.
- **The gateway does not ask the broker about each request.** A token is good for up to 15 minutes, which is how long access can outlast a revoked grant.
- **It answers 500 to everything** while a role with `remote-proxy` lacks its credential, or its rules do not hold. The log says why.

`GET /health` answers 200 once each secret has a value and the broker's keys can be read. It tries no secret.

## Revoking

Whoever `ADMINISTRATORS` names can see and end what others have. The broker refuses everybody else.

| Command | Route | Result |
| --- | --- | --- |
| `telltale access status --person`, `--device` or `--all` | `GET /access/admin/grants` with `person`, `device`, both or neither | The open grants and requests, with whose they are and the ID of each device |
| `telltale access revoke --grant` | `POST /access/grants/{id}/revoke` | Ends one grant or request |
| `telltale access revoke --person`, `--device` or both | `POST /access/admin/revoke` with `person` and `device` in JSON | Ends the sign-ins, refresh tokens too, and then the grants and requests |

A person is an email or a subject. An email is that of when they signed in or asked. `access_events` names the administrator for each grant that ended, and `access_revocations` has each use of `--person` and `--device`. The database refuses to change either.

Revoking ends no Google account. Suspend the account too, or whoever has it can sign in again.

## Signing for clouds and clusters

The broker is an OpenID Connect issuer. [AWS](../docs/access-proxy/aws.md#trust-the-broker), [Kubernetes](../docs/access-proxy/kubernetes.md#trust-the-broker) and [Google Cloud](../docs/access-proxy/gcp.md#trust-the-broker) read its keys from `/.well-known/openid-configuration` and `/.well-known/jwks.json`. Its address is part of that trust: a broker that moves has to be trusted again everywhere.

A token for the group lookup has the subject `service:groups`. Let that subject alone act as the service account.

### Replacing the signing key

1. Bind the new key as `OTHER_SIGNING_KEY` and deploy. It is published, and signs nothing.
2. Wait until all that trust the broker have read it. How long each keeps the keys that it has read is up to it.
3. Swap the two bindings and deploy.
4. An hour later, no token of the old key is left. Remove `OTHER_SIGNING_KEY`.

If a key may have leaked, replace it at once and leave the old one out. Credentials fail until everybody has read the new key.

## What it relies on

- **A sign-in belongs to a device.** Each request brings a proof made with the device's key ([DPoP](https://datatracker.ietf.org/doc/html/rfc9449)), and each proof works once. A copied token opens nothing.
- **Only telltale's command line can sign in**, for 12 hours, with an email that the provider has verified.
- **No step happens without a record of it.** The database refuses to change or delete a row of `access_events`.
- **Groups are looked up each time** that a person asks, so leaving one counts at once. If Google, the database or the keys of an issuer cannot be read, nobody gets in: the answer is 503, and 401 only where the token itself is not good. Without `GOOGLE_GROUPS`, a group in a policy matches nobody from Google.
- **The broker asks AWS itself**, so that nobody can leave out the limits of their role. A credential is over within 15 minutes, which is how long one can outlast a revoked grant. The exception is a GitHub App's token: GitHub ends it after an hour and has none that is shorter. A service that swaps an `oidc` token decides on its own lifetime too.

The log has a line for each sign-in and each request, with the caller and the outcome, and never a token.
