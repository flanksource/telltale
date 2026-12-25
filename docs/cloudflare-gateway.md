# Cloudflare gateway

The gateway lets GitHub Actions deploy to Cloudflare without a stored Cloudflare token. It is a Worker in your own account that stands in for Cloudflare's API:

1. A job sends the token GitHub signs for it, in place of a Cloudflare token.
2. The gateway checks who signed it, and works out what the request would do.
3. Your [Cedar](https://www.cedarpolicy.com) policy decides.
4. What the policy permits goes on to Cloudflare with the real token, which no job ever sees.

It reads the requests Wrangler makes to deploy a Worker, migrate a D1 database and upload to R2 most closely, and knows most others by Cloudflare's own permissions, such as `d1:write`. The [reference](https://github.com/flanksource/telltale/tree/main/gateway#readme) has every kind of action, attachment and binding.

This guide uses an app called `shop`, in the repository `acme/shop`. Replace its names and IDs with yours. `curl -s https://api.github.com/repos/acme/shop` shows a public repository's ID as `id`, and the organization's as `owner.id`.

## Download a release

Take the gateway's files from a [telltale release](https://github.com/flanksource/telltale/releases) into `dist`, and check them:

```sh
mkdir -p dist
cd dist
for file in gateway.js gateway.wasm check.js core.wasm cedar.wasm gateway.cedarschema SHA256SUMS; do
  curl -fsSLO "https://github.com/flanksource/telltale/releases/download/$VERSION/$file"
done
grep -E ' (gateway\.|check\.|core\.|cedar\.)' SHA256SUMS | shasum -a 256 -c -
```

`SHA256SUMS` also lists the files of the [MCP gateway](https://github.com/flanksource/telltale/blob/main/gateway/MCP.md), which this one does not need. Set `VERSION` to v0.0.31 or later, which knows everything this guide uses. To notice a release that was replaced, also write down the checksum of `SHA256SUMS` itself.

## Write the policy

Whatever no rule permits is refused. Save this as `policy.cedar`:

```txt
@id("shop-deploy")
permit (
  principal,
  action in [
    Action::"worker:read",
    Action::"worker:upload-assets",
    Action::"worker:upload",
    Action::"worker:replace",
    Action::"worker:deploy",
    Action::"worker:configure",
    Action::"worker:set-domains"
  ],
  resource == Worker::"shop"
)
when {
  context.repository_id == "1234567" &&
  context.ref == "refs/heads/main" &&
  context.workflow_ref == "acme/shop/.github/workflows/deploy.yml@refs/heads/main" &&
  ["d1:11111111-2222-4333-8444-555555555555"].containsAll(context.attachments) &&
  ["shop.example.com"].containsAll(context.hostnames)
};

@id("shop-database")
permit (principal, action == Action::"d1:query", resource == D1Database::"11111111-2222-4333-8444-555555555555")
when {
  context.repository_id == "1234567" &&
  context.ref == "refs/heads/main" &&
  context.workflow_ref == "acme/shop/.github/workflows/deploy.yml@refs/heads/main"
};

// Wrangler looks these up before it deploys.
@id("shop-lookups")
permit (
  principal,
  action in [Action::"account:list-workers", Action::"account:read-subdomain", Action::"zone:find", Action::"zone:read-routes"],
  resource
)
when {
  context.repository_id == "1234567" &&
  context.ref == "refs/heads/main" &&
  context.workflow_ref == "acme/shop/.github/workflows/deploy.yml@refs/heads/main"
};
```

- Pin `repository_id`, not the name. Somebody else can take a name you gave up.
- Pin `ref` and `workflow_ref`, or any branch and any workflow of the repository may deploy.
- To let a job create its database too, permit `action in Action::"d1:write", resource in D1DatabaseName::"shop"` in place of the ID, and compare `context.attachments_by_name` with `"d1:shop"`.
- Keep the comparison with `context.attachments`. Without it, an app can attach another app's database to itself.

Then say in `cases.json` what must be allowed and what must not:

```json
{
  "account": "0123456789abcdef0123456789abcdef",
  "jobs": {
    "deploy": {
      "sub": "repo:acme/shop:ref:refs/heads/main",
      "repository": "acme/shop",
      "repository_id": "1234567",
      "ref": "refs/heads/main",
      "workflow_ref": "acme/shop/.github/workflows/deploy.yml@refs/heads/main"
    }
  },
  "cases": [
    {
      "name": "reads its own Worker",
      "job": "deploy",
      "allow": true,
      "method": "GET",
      "target": "/client/v4/accounts/0123456789abcdef0123456789abcdef/workers/services/shop"
    },
    {
      "name": "reads another Worker",
      "job": "deploy",
      "allow": false,
      "method": "GET",
      "target": "/client/v4/accounts/0123456789abcdef0123456789abcdef/workers/services/billing"
    },
    {
      "name": "attaches another app's database",
      "job": "deploy",
      "allow": false,
      "method": "POST",
      "target": "/client/v4/accounts/0123456789abcdef0123456789abcdef/workers/scripts/shop/versions?bindings_inherit=strict",
      "body": {
        "main_module": "index.js",
        "bindings": [{ "name": "DB", "type": "d1", "id": "99999999-2222-4333-8444-555555555555" }]
      }
    }
  ]
}
```

Check both, now and after every change:

```sh
node dist/check.js policy.cedar cases.json
cp policy.cedar dist/policy.cedar
```

## Store the Cloudflare token

Create an account API token that may edit Workers scripts, D1 and the routes of your zone, and no more than your jobs need together. Leave R2 out: you attach buckets to the gateway instead. Put the token in [Secrets Store](https://developers.cloudflare.com/secrets-store/).

## Deploy the gateway

Save this as `wrangler.toml`, and run `npx wrangler deploy` with a login of your own:

```toml
name = "cloudflare-gateway"
main = "dist/gateway.js"
account_id = "0123456789abcdef0123456789abcdef"
compatibility_date = "2026-07-01"
no_bundle = true
workers_dev = false
preview_urls = false
routes = [{ pattern = "gateway.example.com", custom_domain = true }]

[[rules]]
type = "CompiledWasm"
globs = ["gateway.wasm"]

[[rules]]
type = "Text"
globs = ["policy.cedar"]

[vars]
ACCOUNT_ID = "0123456789abcdef0123456789abcdef"
AUDIENCE = "https://gateway.example.com"
OWNER_ID = "7654321"
WORKER = "cloudflare-gateway"

[[secrets_store_secrets]]
binding = "CLOUDFLARE_TOKEN"
store_id = "fedcba9876543210fedcba9876543210"
secret_name = "cloudflare-gateway-token"

[[ratelimits]]
name = "RATE_LIMIT"
namespace_id = "2001"
simple = { limit = 40, period = 10 }
```

`curl https://gateway.example.com/health` answers 200 once the policy loads and the token can be read.

### Rate limit

Anybody can send requests to the gateway, and each one that gets past the first checks starts the program. `RATE_LIMIT` holds back an address that keeps doing so.

- 40 requests in 10 seconds suits Wrangler. Batches of static files are not counted, however many an app has.
- Whoever sends more is refused with status 429 and `Retry-After: 10`.
- **It is not exact.** Cloudflare counts a little behind, and separately in each location. A short burst can pass, and a steady 15 requests a second lost about a third of them, not three quarters. It makes a flood cheaper, and does not stop one.
- `namespace_id` is any whole number that no other rate limit in your account uses. Two with the same number share their counters.
- Without the binding there is no limit.

### R2 buckets

Attach each bucket jobs may upload to, and name its binding in `BUCKETS`. The policy still has to permit the upload:

```toml
[vars.BUCKETS]
shop-photos = "SHOP_PHOTOS"

[[r2_buckets]]
binding = "SHOP_PHOTOS"
bucket_name = "shop-photos"
```

## Deploy an app through it

Set both `workers_dev` and `preview_urls` in the app's own Wrangler configuration. Then in `acme/shop`:

```yaml
permissions:
  contents: read
  id-token: write
steps:
  - uses: actions/checkout@v4
  - run: |
      token=$(curl -fsS -H "Authorization: Bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=https://gateway.example.com" | jq -re .value)
      echo "::add-mask::$token"
      CLOUDFLARE_API_TOKEN="$token" npx wrangler deploy
    env:
      CLOUDFLARE_API_BASE_URL: https://gateway.example.com/client/v4
      CLOUDFLARE_ACCOUNT_ID: 0123456789abcdef0123456789abcdef
```

GitHub's token is short-lived, so fetch a new one in each step that needs it.

## When something is refused

The Worker's logs have a line for each decision, with the repository, the operation and the rule. Turn on `[observability]` to keep them.

| What you see | What to do |
| --- | --- |
| 401 | The job's token has expired, is for another audience, or comes from another organization. Fetch it in the same step, and compare `AUDIENCE` and `OWNER_ID` |
| 403, refused by the policy | Add the request to `cases.json`, and then to `policy.cedar` if it should be allowed |
| 403, an unknown request | The gateway does not know this request, or [no policy may allow it](https://github.com/flanksource/telltale/tree/main/gateway#deploying-workers). A newer Wrangler may have started to make it: use a version from the [reference](https://github.com/flanksource/telltale/tree/main/gateway#what-it-knows) |
| 429 | Too many requests from one address. Wait 10 seconds |

What is turned away before the program starts, such as with 429, is not in the logs.
