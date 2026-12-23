# Cloudflare gateway

A Worker that stands in for Cloudflare's API, so GitHub Actions jobs can deploy without a stored Cloudflare token, and with less access than a Cloudflare token can express: one database, one folder of a bucket, and only the bindings a policy lists.

A job sends its GitHub OIDC token as its API token. The gateway checks GitHub's signature, works out what the request would do, asks a [Cedar](https://www.cedarpolicy.com) policy, and forwards what it permits with the real token. It refuses any request it does not know, and logs one line for each decision.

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

The requests that `wrangler deploy`, `wrangler d1 migrations apply` and `wrangler r2 object put` make. `pkg/proxy/cloudflare` names them, and `src/gateway.cedarschema` lists the actions, resources and context a policy can use.

- `context.attachments` is everything outside the Worker that a new version could use, such as `d1:<id>`, `r2:<bucket>` or `service:<worker>`. Compare it with `[...].containsAll(context.attachments)`. An unknown kind of binding is refused before the policy is asked.
- `context.hostnames` is every address a request makes a Worker answer on. `workers.dev` stands for its workers.dev addresses.
- `context.key` is the R2 object an upload writes.

Pin a repository by `repository_id` and `repository_owner_id`, never by name, and pin `ref` and `workflow_ref`. GitHub gives anyone's jobs a token for any audience.

## What it cannot do

It does not read SQL, so a job that may query a database may change anything in it. A workflow that may deploy a Worker controls what that Worker does with its own bindings.

Wrangler uploads static files with a short-lived token Cloudflare gives it for one session. The gateway passes those requests on with that token, and never adds the real one.

## Deploying

A release holds `gateway.js`, `core.wasm` and `SHA256SUMS`, and `check.js` with the files it needs. Deploy `gateway.js` without bundling, with `core.wasm` and your `policy.cedar` beside it as modules, and these bindings:

| Binding | Contents |
| --- | --- |
| `ACCOUNT_ID` | The Cloudflare account it serves |
| `AUDIENCE` | What jobs request a GitHub token for: the gateway's own address |
| `CLOUDFLARE_TOKEN` | A Secrets Store secret holding the real token, with no more access than all jobs together need |

To let jobs upload to R2, attach each bucket to the gateway with an R2 binding, and set `BUCKETS` to an object with the binding for each bucket name, such as `{"my-files": "MY_FILES"}`. The gateway then writes to it directly, and the real token needs no access to R2. That is narrower: Cloudflare's API accepts only tokens that may edit every bucket.

`GET /health` answers 200 once the policy loads and the token can be read.

Check a policy first:

```sh
node check.js policy.cedar cases.json
```

It validates the policy against the schema, then decides each request in `cases.json` with both the gateway's core and Cedar's own engine, and fails unless both decide as the case says.

## Development

`task gateway:build` builds everything into `dist`, which the specs in `test` run against. `core.wasm` is `cmd/gateway-wasm`, compiled from Go.
