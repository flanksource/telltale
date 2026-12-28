---
description: Let GitHub Actions deploy to Cloudflare without a stored Cloudflare token, through a Worker that checks each request against your policy.
---

# Cloudflare gateway

The gateway lets GitHub Actions deploy to Cloudflare without a stored Cloudflare token. It is a Worker in your own account that stands in for Cloudflare's API, and it can give less access than a Cloudflare token can express: one database, one folder of a bucket, and only the bindings that a policy lists.

1. A job sends the token GitHub signs for it, in place of a Cloudflare token.
2. The gateway checks who signed it, and works out what the request would do.
3. Your [Cedar](https://www.cedarpolicy.com) policy decides.
4. What the policy permits goes on to Cloudflare with the real token, which no job ever sees. A request that the gateway does not know is refused.

It reads the requests Wrangler makes to deploy a Worker, migrate a D1 database and upload to R2 most closely, and knows most others by Cloudflare's own permissions, such as `d1:write`. [What policies can name](#what-policies-can-name) has every kind of action, resource, and attachment.

This guide uses an app called `shop`, in the repository `acme/shop`. Replace its names and IDs with yours. `curl -s https://api.github.com/repos/acme/shop` shows a public repository's ID as `id`, and the organization's as `owner.id`.

You need a Cloudflare account with the Workers Paid plan. Each request starts the gateway's program, and the 10 ms of processor time that the Free plan allows is likely too little for that.

## Download a release

Take the gateway's files from a [telltale release](https://github.com/flanksource/telltale/releases) into `dist`, and check them. Set `VERSION` to v0.0.31 or later, which knows everything this guide uses. Secrets from 1Password need v0.0.37 or later:

```sh
mkdir -p dist
cd dist
for file in gateway.js gateway.wasm check.js core.wasm cedar.wasm gateway.cedarschema SHA256SUMS; do
  curl -fsSLO "https://github.com/flanksource/telltale/releases/download/$VERSION/$file"
done
grep -E ' (gateway\.|check\.|core\.|cedar\.)' SHA256SUMS | shasum -a 256 -c -
cd ..
```

`SHA256SUMS` also lists the files of the [MCP gateway](/mcp-gateway), which this one does not need. To notice a release that was replaced, also write down the checksum of `SHA256SUMS` itself.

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

- Pin `repository_id`, and not the name alone. Somebody else can take a name you gave up. [`telltale access policies pin`](/access-policies#name-github-repositories) adds the ID to a name.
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

`check.js` validates the policy against the schema, then decides each request in `cases.json` with both the gateway's rules and Cedar's own engine, and fails unless both decide as the case says. A case for a request that no policy can allow says `"unknown": true`, so a mistyped address cannot pass for a refusal.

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

`curl https://gateway.example.com/health` answers 200 once the policy loads and the token can be read. It does not try the token.

### Rate limit

Anybody can send requests to the gateway, and each one that gets past the first checks starts the program. `RATE_LIMIT` holds back an address that keeps doing so.

- 40 requests in 10 seconds suits Wrangler. Batches of static files are not counted, however many an app has.
- Whoever sends more is refused with status 429 and `Retry-After: 10`.
- **It is not exact.** Cloudflare counts a little behind, and separately in each location. A short burst can pass, and a steady 15 requests a second lost about a third of them, not three quarters. It makes a flood cheaper, and does not stop one.
- `namespace_id` is any whole number that no other rate limit in your account uses. Two with the same number share their counters.
- Without the binding there is no limit.

### R2 buckets

Attach each bucket jobs may upload to, and name its binding in `BUCKETS`. The policy still has to permit the upload. Attach buckets this way rather than giving the real token access to R2: Cloudflare's API accepts only tokens that may edit every bucket.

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

The Worker's logs have a line for each decision, before the request is sent, with the repository, the operation, and the rule, and another for its result. "Outcome unknown" means it was sent, but no answer came back. "Not sent" means nothing was changed. Static files have a line for each batch, without a caller. Turn on `[observability]` to keep the logs.

| What you see | What to do |
| --- | --- |
| 401 | The job's token has expired, is for another audience, or comes from another organization. Fetch it in the same step, and compare `AUDIENCE` and `OWNER_ID` |
| 403, refused by the policy | Add the request to `cases.json`, and then to `policy.cedar` if it should be allowed |
| 403, an unknown request | The gateway does not know this request, or [no policy may allow it](#deploying-workers). A newer Wrangler may have started to make it: use a version from [Deploying Workers](#deploying-workers) |
| 429 | Too many requests from one address. Wait 10 seconds |

What is turned away before the program starts, such as with 429, is not in the logs.

## What policies can name

About 3,400 requests of Cloudflare's API, each with a name for policies, and Cloudflare's own permissions, which hold them. Both come from [Cloudflare's description of its API](https://github.com/cloudflare/api-schemas). `gateway.cedarschema`, which is in each release, lists every action, resource and context a policy can use.

| In a policy | Means |
| --- | --- |
| `action in Action::"d1:write"` | Everything Cloudflare's permission D1 Write covers. Names are in lowercase, with `:` for spaces and punctuation: `mcp:portals:write`, `workers:scripts:read` |
| `action == Action::"d1:database:create"` | One request: the words of its address, and `list`, `get`, `create`, `put`, `patch` or `delete`. `account:` or `zone:` is in front where both have it, and `-one` behind where two requests would share a name |
| `action == Action::"worker:upload"` | One that Wrangler makes to deploy, under the name telltale gave it. These are read more closely, and belong to Cloudflare's permissions too |

- **A permission to write is broad.** `d1:write` also covers exporting and deleting a database, and `workers:scripts:write` deleting a Worker. Pin the resource, and name single requests where that is too much.
- **A permission to read holds only `GET` requests.** Cloudflare puts database queries in D1 Read, because it stops a token that can only read from writing. The gateway's token can write, so here they need `d1:write` or `d1:query`.
- **A `permit` must say which actions it is for.** The gateway does not start with one that leaves them open.
- **Every action is also in `read`, `write` or `delete`**, by the request's method. Use them to forbid: `forbid (principal, action in Action::"delete", resource);`. They hold too much for a `permit`, which the gateway refuses.
- `principal` is `Workload::"github/<sub>"`, with the job's claims as tags. They are in `context` too.
- `resource` is a `Worker`, `Bucket`, `D1Database` or `Zone`, or the `Account` for everything else. `context.path` is the address after the account or zone, such as `access/ai-controls/mcp/portals/p1`.
- `context.body` and `context.query` hold what the request says, and `context.fields` the names at the top of its body:

  ```txt
  context.body.hasTag("name") && context.body.getTag("name") == "GOOGLE_CLIENT_SECRET"
  ```

  A value deeper in the body is under its path, such as `settings.mode` or `rules.0.id`. What may be a secret, an address or longer than 300 characters is left out of `context.body`, though its name is still in `context.fields`. The log has none of it but the name of a new database. For the requests that telltale reads itself, `context.body` is empty.

### Databases by name

A database has no ID until it exists, so a policy can go by its name instead:

```txt
@id("shop-database")
permit (principal, action in Action::"d1:write", resource in D1DatabaseName::"shop")
when { context.repository_id == "1234567" && context.ref == "refs/heads/main" };
```

That covers creating it and everything after. `context.attachments_by_name` has `d1:shop` where `context.attachments` has the ID. The gateway asks Cloudflare what a database is called, for each request that needs it, only if the policy uses one of the two. In `cases.json`, `"databases": {"<id>": "shop"}` says it.

### Deploying Workers

The requests that `wrangler deploy`, `wrangler d1 migrations apply` and `wrangler r2 object put` make, tested with Wrangler 4.112.0 and 4.113.0:

- `worker:upload` stores a version. `worker:deploy` makes a stored one live, and `worker:replace` uploads one that is live at once, which Wrangler does when Durable Object classes change.
- `context.attachments` is everything outside the Worker that a new version could use. Compare it with `[...].containsAll(context.attachments)`. An unknown kind of binding is refused before the policy is asked.

  | Attachment | Meaning |
  | --- | --- |
  | `d1:<id>`, `kv:<id>`, `images` | A database, a namespace, the Images service |
  | `r2:<bucket>`, `r2:<jurisdiction>/<bucket>` | A bucket |
  | `service:<worker>`, then `@<environment>` and `#<entrypoint>` if given | Another Worker, also one that receives its logs |
  | `durable-object:<worker>` | Another Worker's Durable Objects |
  | `email:<sender>`, `email-to:<recipient>` | Who it may write as, and to whom; `*` is anyone |
  | `ratelimit:<namespace>` | A rate limit, whose counters the whole account shares |
  | `telemetry:<destination>`, `logpush` | Where its logs and traces go |

- `context.hostnames` is every address a request makes a Worker answer on. `workers.dev` stands for its workers.dev and preview addresses.
- `context.key` is the R2 object an upload writes.

**Refused whatever the policy says:**

- Requests that would give somebody access without the gateway: creating or changing API tokens, members, their groups and roles, single sign-on, the account itself, and R2 access keys.
- Requests that change a Worker without showing what it attaches: Workers Builds, Pages projects, dispatch namespaces, `workers/workers`, `workers/services`, and uploading code or settings other than as Wrangler does.
- Requests that would change the gateway's own Worker, if `WORKER` names it.
- Requests outside one account or zone, and those with a body that is not JSON.
- A header that changes what a request does, such as `cf-r2-jurisdiction`, because headers are not sent on.

And when deploying: deleting Durable Object classes, which deletes their data; keeping an old binding without naming it, unless it is a plain value or a secret; IDs and hostnames in capitals; a JSON body or metadata over 1 MB; and R2 jurisdictions and storage classes. Wrangler's configuration must set both `workers_dev` and `preview_urls`.

**It cannot judge:** the SQL a job runs; what a version uploaded earlier had attached, when a job deploys it again; and static files, which Wrangler sends with a token from Cloudflare for an upload the policy allowed. A Worker's code can do anything with what is attached to it. And whoever may write to the Secrets Store that holds the gateway's token can break it, though not read it.

## Settings

| Binding | Contents |
| --- | --- |
| `ACCOUNT_ID` | The Cloudflare account it serves |
| `AUDIENCE` | What jobs request a GitHub token for: the gateway's own address |
| `OWNER_ID` | The numeric ID of the GitHub organization it serves. Anybody can get a GitHub token for any audience, so others are refused before their request is read |
| `WORKER` | Optional. The name of the gateway's own Worker, which no request may then change |
| `CLOUDFLARE_TOKEN` | A Secrets Store secret holding the real token, with no more access than all jobs together need. It may hold a reference to [1Password](/mcp-gateway#secrets-from-1password), with `ONEPASSWORD` bound, and each deployment then depends on 1Password too |
| `BUCKETS` | Optional. An object with the R2 binding for each bucket jobs may upload to, such as `{"my-files": "MY_FILES"}` |
| `TRANSFORM` | Optional. [Expressions that change requests and responses](#transforms) |
| `TRANSFORMS` | Needed with `TRANSFORM`. A service binding to the [transform Worker](/mcp-gateway#run-the-transform-worker), with the entrypoint `Transforms` |
| `RATE_LIMIT` | Optional. A [rate limit](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/) for each address. Set it to 40 requests in 10 seconds, or anybody can keep starting the program. Batches of static files are not counted, and Cloudflare counts only roughly |

## Transforms

`TRANSFORM` is an object with a `request` and a `response` expression, or either one, as in an [EgressPolicy](/proxies/credentials#change-requests-and-responses):

```json
{
  "request": "request.path.endsWith(\"/versions\") ? request.merge({\"query\": {\"bindings_inherit\": \"strict\"}}) : request",
  "response": "has(response.body) ? response.merge({\"body\": response.body.omit([\"messages\"])}) : response"
}
```

The policy decides on what `request` gives, and `check.js` doesn't apply it. An expression never sees a token. One that fails lets nothing through, and `/health` answers 500 when one doesn't compile. The modules of an upload are not read, and batches of static files are not transformed. Each expression adds about 0.1 seconds.
