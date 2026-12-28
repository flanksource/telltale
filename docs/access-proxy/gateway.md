---
description: Deploy the access gateway, which holds the secrets for remote-proxy roles and checks each request.
---

# Run the access gateway

The access gateway opens roles with the access `remote-proxy`: Anthropic, OpenAI, Cloudflare, Model Context Protocol (MCP) servers and other HTTP APIs. These need a stored secret, such as an API key. The gateway holds it, so that neither the people who use a role nor the broker ever has it. You need the gateway only for such roles.

## Choose where it runs

| | [On Kubernetes](/access-proxy/gateway-kubernetes) | On Cloudflare, described below |
| --- | --- | --- |
| Broker | On Kubernetes, run by the operator | On [Cloudflare](/access-proxy/broker-cloudflare) or [Kubernetes](/access-proxy/broker-kubernetes) |
| What you make | An `AccessGateway` resource | A Worker, deployed with Wrangler |
| Credentials | From a Secret or a vault, or exchanged at the broker | In Secrets Store, or from 1Password |
| A changed policy | Counts at once | Counts once you deploy the Worker again |
| Services in the cluster | Yes | No |
| A role with a mistake | The others go on | The whole gateway stops |

If your broker runs on Kubernetes, use the gateway on Kubernetes, unless the cluster can't have a public address. Then let the operator [publish the gateway at Cloudflare](/access-proxy/gateway-publish) for you, and skip the rest of this page.

## What happens to a request

1. Somebody asks the broker for a role. The broker gives them the address of the role on the gateway, and a token for it that lasts up to 15 minutes.
2. Their tool sends its requests to `https://access-gateway.example.com/<role>/…` with that token. [`telltale access exec`](/access-proxy/setup#through-the-gateway) sees to that, and gets new tokens.
3. The gateway checks that the broker signed the token for this role, that the role covers the request, and that the [rules](/access-proxy/rules#proxy-request-actions) of the policy and the role allow it.
4. It takes the token off, adds the secret, and sends the request on to the one address that the secret is for.

It refuses requests from web pages, whatever token they bring.

## Run it on Cloudflare

The rest of this page is about the Worker. You need:

- A broker with an address on a domain of your own. A Worker can't reach another one at a `workers.dev` address in the same account, and the gateway has to read the broker's keys.
- The Workers Paid plan, as for a [broker on Cloudflare](/access-proxy/broker-cloudflare).
- The same policies as the broker has, as one file.

Create a key for the gateway with each service, with no more access than all the roles that name it need together.

## Download a release

Work in a new folder, since the broker's own has a `dist` and a `wrangler.toml` too. Use the release of your broker, v0.0.43 or later:

```sh
mkdir -p access-gateway/dist
cd access-gateway/dist
for file in access-gateway.js access-gateway.wasm SHA256SUMS; do
  curl -fsSLO "https://github.com/flanksource/telltale/releases/download/$VERSION/$file"
done
grep ' access-gateway\.' SHA256SUMS | shasum -a 256 -c -
cd ..
```

Copy the broker's policies to `dist/policies.yaml`. For a broker on Kubernetes, use the files that you apply to its namespace, separated by `---`.

## Configure and deploy

This is for the roles of the [Anthropic](/access-proxy/anthropic) and [HTTP](/access-proxy/http) guides. Save it as `wrangler.toml` beside `dist`:

```toml
name = "access-gateway"
main = "dist/access-gateway.js"
compatibility_date = "2026-07-01"
no_bundle = true
workers_dev = false
preview_urls = false
routes = [{ pattern = "access-gateway.example.com", custom_domain = true }]

[[rules]]
type = "CompiledWasm"
globs = ["access-gateway.wasm"]
fallthrough = false

[[rules]]
type = "Text"
globs = ["policies.yaml"]
fallthrough = false

[vars]
BROKER = "https://access.example.com"
GATEWAY = "https://access-gateway.example.com"
CREDENTIALS = '''
{
  "writing-key": {"origin": "https://api.anthropic.com", "secret": "ANTHROPIC_KEY"},
  "billing": {"origin": "https://billing.example.com", "secret": "BILLING_KEY", "header": "X-Billing-Key"}
}
'''

# The policy of the HTTP guide has transforms. Leave this out if yours have none.
[[services]]
binding = "TRANSFORMS"
service = "telltale-transform"
entrypoint = "Transforms"

[[secrets_store_secrets]]
binding = "ANTHROPIC_KEY"
store_id = "fedcba9876543210fedcba9876543210"
secret_name = "access-anthropic-key"

[[secrets_store_secrets]]
binding = "BILLING_KEY"
store_id = "fedcba9876543210fedcba9876543210"
secret_name = "access-billing-key"

[observability]
enabled = true
```

If a policy has transforms, deploy the [transform Worker](/access-proxy/broker-cloudflare#run-transforms) first. Add the keys to [Secrets Store](https://developers.cloudflare.com/secrets-store/), then deploy:

```sh
npx wrangler deploy
curl https://access-gateway.example.com/health
```

`{"ok":true}` says that the policies hold, each secret has a value and the broker's keys can be read. No secret is tried.

Last, tell the broker where the gateway is, and deploy it. On Cloudflare, set `GATEWAY = "https://access-gateway.example.com"`. On Kubernetes, set `accessGateway` in the `AccessBroker`, and leave out `accessGatewayNamespace`. Without this, the broker grants the roles, but nothing can be opened with them.

## Make a Cloudflare token

For [Cloudflare roles](/access-proxy/cloudflare), the gateway needs an API token. A command makes one and puts it into Secrets Store, so nobody sees it. It needs a release newer than v0.0.54.

You sign in to Cloudflare in your browser, as a Super Administrator or with the role **API Token Provisioning**. The login goes through an OAuth client of your own Cloudflare account, which you make once:

1. Open **Manage Account** > **OAuth clients** and create a client.
2. Choose the response type `code`, the grant type Authorization Code and the token authentication `none`, and enter the redirect URL `http://localhost:8878/callback`.
3. Add the scopes `account-api-tokens.write` and `secrets-store.write`, and one for each permission that your tokens need, such as `dns.write`. Make those optional.
4. Leave the client private, and pass its ID with `--client-id`. The client has no secret.

```sh
telltale access cloudflare-token create \
  --client-id 00112233445566778899aabbccddeeff \
  --account 0123456789abcdef0123456789abcdef --zone 89abcdef0123456789abcdef01234567 \
  --permission "DNS Write" --name access-gateway-dns \
  --store fedcba9876543210fedcba9876543210 --secret access-cloudflare-dns
```

This only shows what it would do. Add `--apply` to do it. The login ends with the command, and nothing of it is kept.

- `--permission` is a permission's name in Cloudflare. Repeat it for more. The login asks for the same permissions, since Cloudflare gives a token no more than its maker has.
- The scope of `DNS Write` is `dns.write`, and most others follow that pattern. Where Cloudflare calls it something else, name it: `--permission "<name>=<scope>"`.
- `--zone` is the one zone that permissions such as `DNS Write` are for. Permissions such as `Workers Scripts Write` are for the whole account.
- Without a browser, set `CLOUDFLARE_API_TOKEN` to a token with **Account API Tokens Write**, **Secrets Store Write** and the permissions of the new token.
- If the token doesn't work or can't be stored, the command deletes it again.

Make a token for each kind of work, not one for all. For a role that deploys Workers to one zone:

```sh
telltale access cloudflare-token create \
  --client-id 00112233445566778899aabbccddeeff \
  --account 0123456789abcdef0123456789abcdef --zone 89abcdef0123456789abcdef01234567 \
  --permission "Workers Scripts Write" --permission "Workers Routes Write" --name access-gateway-workers \
  --store fedcba9876543210fedcba9876543210 --secret access-cloudflare-workers
```

The token lasts a year, or as long as `--days` says. To replace it, run the same command again: the secret gets the new value. Then revoke the old token in Cloudflare. Each token has its last day in its name.

## Settings

| Binding | Contents |
| --- | --- |
| `BROKER` | Required. The broker's address, exactly as the broker has it |
| `GATEWAY` | Required. The gateway's own address, the same as the broker's `GATEWAY` or `accessGateway` |
| `CREDENTIALS` | Each secret by its name in the policies: the only `origin` that it may go to, the binding that holds the `secret`, and a `header` if it isn't sent as a bearer token. A key for Anthropic goes in `X-Api-Key` by itself |
| `TRANSFORMS` | Needed by policies with a `transform` on requests, responses or tools. The [same Worker](/access-proxy/broker-cloudflare#run-transforms) as the broker's |
| `RATE_LIMIT` | A [rate limit](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/) for each address |

`secret` can also be a reference to 1Password, such as `op://access/anthropic/key`, if you bind the Worker that [reads 1Password](/mcp-gateway).

The gateway keeps no state, so there is nothing to back up. A new secret in Secrets Store needs no deployment.

## Try it

As somebody whom the policy names, on your own computer:

```sh
telltale access request writing-assistant --duration 15m --reason "Try the gateway"
telltale access exec writing-assistant -- claude --model claude-sonnet-example
```

The gateway's log has a line for each request, with the caller, the role, the rules that decided and the outcome. It never has a token, a body or a secret.

## Look after it

- **Deploy the gateway after every policy change**, also if your broker runs on Kubernetes and takes up changes by itself. The gateway has its own copy of the policies.
- **A difference stops the role.** If what a role opens, its approval or its approvers are not the same in both, the gateway refuses the token with 403. If the rules in `policy` or the expressions in `transform` differ, it refuses with 403 and the code `rules_changed`. `telltale access exec` then gets a new token once, and sends the request again if it still has all of it, which is up to 8 MiB.
- **Ending a grant takes up to 15 minutes here.** The gateway doesn't ask the broker about each request, so a token that was given out is good until it ends.
- **One mistake stops all of it.** It answers 500 to everything while a role with `remote-proxy` lacks its credential, or its rules don't hold.
- **Upgrade the broker first**, and then the gateway, by deploying the files of the broker's release. A broker of v0.0.52 or before doesn't say which rules a token is for, and a newer gateway refuses its tokens.

## When something fails

| What you see | What to do |
| --- | --- |
| `/health` answers 500 | The log has the reason, such as a name in `credential` that `CREDENTIALS` doesn't have |
| 401 | The token has ended, or `BROKER` or `GATEWAY` isn't the same as in the broker |
| 403, "is another here than the broker granted" | The two have different policies. Deploy both, then ask for the role again |
| 403 with the code `rules_changed` | The two have other rules or transforms. Deploy both |
| 403 that says to upgrade the broker | The broker is older than the gateway. Upgrade it first |
| 503 | The gateway can't read the broker's keys now. Its log says why |
| 403, "does not cover this request" | The role doesn't have this model, path, method or permission. An AI request over 16 MiB is refused too |
| 502, "refused the gateway's own credential" | The service doesn't accept the key. Replace it in Secrets Store |
