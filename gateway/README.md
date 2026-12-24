# Cloudflare gateway

A Worker that stands in for Cloudflare's API, so GitHub Actions jobs can deploy without a stored Cloudflare token, and with less access than a Cloudflare token can express: one database, one folder of a bucket, and only the bindings a policy lists.

A job sends its GitHub OIDC token as its API token. The gateway checks it, works out what the request would do, asks a [Cedar](https://www.cedarpolicy.com) policy, and sends what it permits on with the real token. It refuses any request it does not know.

It is telltale's egress proxy, compiled from Go: `pkg/proxy/identity` checks the token, `pkg/proxy/egress` decides, `pkg/proxy/cloudflare` reads the request, and `pkg/proxy/gateway` serves it. `src/worker.mjs` starts it for each request, after turning away tokens that say themselves that they are for someone else.

[Set up the gateway](../docs/cloudflare-gateway.md) goes through it step by step. This page is the reference. The [MCP gateway](MCP.md) is a Worker of its own, built beside it.

```yaml
permissions:
  contents: read
  id-token: write
steps:
  - run: |
      token=$(curl -fsS -H "Authorization: Bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=https://gateway.example.com" | jq -re .value)
      echo "::add-mask::$token"
      CLOUDFLARE_API_TOKEN="$token" npx wrangler deploy
    env:
      CLOUDFLARE_API_BASE_URL: https://gateway.example.com/client/v4
      CLOUDFLARE_ACCOUNT_ID: 0123456789abcdef0123456789abcdef
```

GitHub's token is short-lived, so fetch one in each step that needs it.

## What it knows

The requests that `wrangler deploy`, `wrangler d1 migrations apply` and `wrangler r2 object put` make, tested with Wrangler 4.112.0 and 4.113.0. `src/gateway.cedarschema` lists the actions, resources and context a policy can use.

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

**Refused whatever the policy says:** deleting Durable Object classes, which deletes their data; keeping an old binding without naming it, unless it is a plain value or a secret; IDs and hostnames in capitals; a JSON body or metadata over 1 MB; and R2 jurisdictions and storage classes. Wrangler's configuration must set both `workers_dev` and `preview_urls`.

**It cannot judge:** the SQL a job runs; what a version uploaded earlier had attached, when a job deploys it again; and static files, which Wrangler sends with a token from Cloudflare for an upload the policy allowed. A Worker's code can do anything with what is attached to it.

## Deploying

A release holds `gateway.js`, `gateway.wasm` and `SHA256SUMS`, and `check.js` with the files it needs. Deploy `gateway.js` without bundling, with `gateway.wasm` and your `policy.cedar` beside it as modules, and these bindings:

| Binding | Contents |
| --- | --- |
| `ACCOUNT_ID` | The Cloudflare account it serves |
| `AUDIENCE` | What jobs request a GitHub token for: the gateway's own address |
| `OWNER_ID` | The numeric ID of the GitHub organization it serves. Anybody can get a GitHub token for any audience, so others are refused before their request is read |
| `CLOUDFLARE_TOKEN` | A Secrets Store secret holding the real token, with no more access than all jobs together need |
| `BUCKETS` | Optional. An object with the R2 binding for each bucket jobs may upload to, such as `{"my-files": "MY_FILES"}` |
| `TRANSFORM` | Optional. [Expressions that change requests and responses](#transforms) |
| `TRANSFORMS` | Needed with `TRANSFORM`. A service binding to the [transform Worker](MCP.md#deploying), with the entrypoint `Transforms` |
| `RATE_LIMIT` | Optional. A [rate limit](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/) for each address. Set it to 40 requests in 10 seconds, or anybody can keep starting the program. Batches of static files are not counted, and Cloudflare counts only roughly |

Attach buckets this way rather than giving the real token access to R2: Cloudflare's API accepts only tokens that may edit every bucket.

`GET /health` answers 200 once the policy loads and the token can be read. It does not try the token.

**The log** has a line for each decision, before the request is sent, and one for its result. "Outcome unknown" means it was sent, but no answer came back; "not sent" means nothing was changed. Static files have a line for each batch, without a caller. What `src/worker.mjs` turns away is not logged.

### Transforms

`TRANSFORM` is an object with a `request` and a `response` expression, or either one, as in an [EgressPolicy](../docs/proxies/credentials.md#change-requests-and-responses):

```json
{
  "request": "request.path.endsWith(\"/versions\") ? request.merge({\"query\": {\"bindings_inherit\": \"strict\"}}) : request",
  "response": "has(response.body) ? response.merge({\"body\": response.body.omit([\"messages\"])}) : response"
}
```

The policy decides on what `request` gives, and `check.js` doesn't apply it. An expression never sees a token. One that fails lets nothing through, and `/health` answers 500 when one doesn't compile. The modules of an upload are not read, and batches of static files are not transformed. Each expression adds about 0.1 seconds.

Check a policy first:

```sh
node check.js policy.cedar cases.json
```

It validates the policy against the schema, then decides each request in `cases.json` with both the gateway's rules and Cedar's own engine, and fails unless both decide as the case says. A case for a request that no policy can allow says `"unknown": true`, so a mistyped address cannot pass for a refusal.

## Development

`task gateway:build` builds everything into `dist`, which the specs in `test` run against. `test/runtime.test.ts`, `test/transform.test.ts` and `test/mcp.test.ts` run it in Cloudflare's own runtime, and `test/worker.test.ts` in Node, where more can be made to go wrong. The gateway itself has its specs in Go.
