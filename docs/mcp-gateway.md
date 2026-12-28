---
description: Run a Cloudflare Worker that lets agents and people use the tools of MCP servers, without ever seeing the servers' credentials.
---

# MCP gateway

The MCP gateway is a Worker, in your own Cloudflare account, that stands between agents and servers that speak the Model Context Protocol (MCP). An agent sends the token that its platform signed for it, or the one that its app got when a [person signed in](#let-people-sign-in). The gateway checks it, asks your [Cedar](https://www.cedarpolicy.com) policies, and sends what they permit on with the server's real credential, which the agent never sees.

An `EgressPolicy` opens a server: its address, its credential, who may use which tools, and what is changed on the way are one document. Writing it to the gateway's database opens the server at `/<name>/mcp` for the next request, and deleting it closes the server. Neither needs a deployment.

This guide deploys the gateway, opens one server to a GitHub Actions job, and then lets people sign in. Replace the names, addresses, and IDs with yours. You need a Cloudflare account with a domain and the Workers Paid plan, and `npx wrangler` signed in to it. Each request starts the gateway's program, and the 10 ms of processor time that the Free plan allows is likely too little for that. To open MCP tools as a role that people ask for and that ends, use the [Access Proxy](/access-proxy/mcp) instead.

## Download a release

Take the gateway's files from a [Telltale release](https://github.com/flanksource/telltale/releases) into `dist`, and check them. Set `VERSION` to the release, such as `v0.0.47`:

```sh
mkdir -p dist
cd dist
for file in mcp.js mcp.wasm mcp.sql SHA256SUMS; do
  curl -fsSLO "https://github.com/flanksource/telltale/releases/download/$VERSION/$file"
done
grep ' mcp\.' SHA256SUMS | shasum -a 256 -c -
cd ..
```

## Deploy the gateway

Deploy it as its own Worker. It should share nothing with the [Cloudflare gateway](/cloudflare-gateway), which holds a token that can deploy.

1. Make the database, and note the ID that it prints:

   ```sh
   npx wrangler d1 create mcp
   ```

2. Save the rules for the whole deployment as `dist/policy.cedar`. They apply to every server, and what they forbid stays forbidden, whatever a server's own policy says. The file must hold at least one rule, and each rule needs an `@id`:

   ```txt
   @id("only-our-repositories")
   forbid (principal is Workload, action, resource)
   when { principal.issuer == "github" }
   unless { principal.hasTag("repository_owner_id") && principal.getTag("repository_owner_id") == "123456" };
   ```

3. Save this as `wrangler.toml` beside `dist`:

   ```toml
   name = "mcp-gateway"
   main = "dist/mcp.js"
   compatibility_date = "2026-07-01"
   no_bundle = true
   workers_dev = false
   preview_urls = false
   routes = [{ pattern = "mcp.example.com", custom_domain = true }]

   [[rules]]
   type = "CompiledWasm"
   globs = ["mcp.wasm"]
   fallthrough = false

   [[rules]]
   type = "Text"
   globs = ["policy.cedar"]
   fallthrough = false

   [vars]
   ISSUERS = '''
   [{
     "name": "github",
     "issuer": "https://token.actions.githubusercontent.com",
     "audience": "https://mcp.example.com",
     "jwks": "https://token.actions.githubusercontent.com/.well-known/jwks",
     "require": {"repository_owner_id": "123456"}
   }]
   '''
   CREDENTIALS = '''
   {"browser-use": {"origin": "https://api.browser-use.com", "secret": "BROWSER_USE_API_KEY"}}
   '''

   [[d1_databases]]
   binding = "DB"
   database_name = "mcp"
   database_id = "11111111-2222-4333-8444-555555555555"

   [[secrets_store_secrets]]
   binding = "BROWSER_USE_API_KEY"
   store_id = "fedcba9876543210fedcba9876543210"
   secret_name = "mcp-browser-use"

   [[ratelimits]]
   name = "RATE_LIMIT"
   namespace_id = "2002"
   simple = { limit = 40, period = 10 }

   [observability]
   enabled = true
   ```

4. Add the tables to the database. Do this again with each new release: it adds only the tables that are not there yet.

   ```sh
   npx wrangler d1 execute mcp --remote --file dist/mcp.sql
   ```

5. Put the server's key into the [Secrets Store](https://developers.cloudflare.com/secrets-store/), then deploy and check:

   ```sh
   npx wrangler deploy
   curl https://mcp.example.com/health
   ```

`GET /health` answers 200 once the policy loads, the database answers, every credential can be read, and the sign-in provider can be reached. It does not try the credentials.

:::warning
Anybody can get a GitHub token for any audience, so always `require` your organization. And whoever can write to the database can open servers, so give that to as few people as may change `policy.cedar`.
:::

## Open a server

Save this as `browser-use.yaml`:

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: EgressPolicy
metadata: {name: browser-use}
spec:
  mcp:
    url: https://api.browser-use.com/v3/mcp
    credential: browser-use
  policy: |
    @id("shop-tests")
    permit (
      principal is Workload,
      action in [
        Action::"mcp:connect",
        Action::"browser-use/run_session",
        Action::"browser-use/get_session"
      ],
      resource == Server::"browser-use"
    )
    when {
      principal.issuer == "github" &&
      principal.hasTag("repository_id") && principal.getTag("repository_id") == "1234567" &&
      principal.hasTag("ref") && principal.getTag("ref") == "refs/heads/main"
    };
```

Check it, then write it to the database:

```sh
telltale policies validate browser-use.yaml
printf "INSERT OR REPLACE INTO egress_policies (name, document) VALUES ('browser-use', '%s');" "$(sed "s/'/''/g" browser-use.yaml)" > add.sql
npx wrangler d1 execute mcp --remote --file add.sql
```

An agent connects to `https://mcp.example.com/browser-use/mcp` with its token as `Authorization: Bearer`. To close the server, delete its row:

```sh
npx wrangler d1 execute mcp --remote --command "DELETE FROM egress_policies WHERE name = 'browser-use'"
```

## Let people sign in

With `SIGN_IN`, people use the gateway from an app of theirs: Claude, an editor or anything else that speaks MCP's sign-in. The app needs only the address of a server. It finds the rest from there, and sends the person to a page that names the app and the server, then to Google, then back.

First make an OAuth client of the type "Web application" in the [Google Cloud console](https://console.cloud.google.com/auth/clients), with `https://mcp.example.com/callback` as its only redirect URI. Put its secret into the Secrets Store, and bind it in `wrangler.toml`:

```toml
[[secrets_store_secrets]]
binding = "GOOGLE_CLIENT_SECRET"
store_id = "fedcba9876543210fedcba9876543210"
secret_name = "mcp-google-client-secret"
```

Put the rest into `SIGN_IN`, under the `[vars]` that is there already:

```toml
SIGN_IN = '''
{
  "address": "https://mcp.example.com",
  "provider": {
    "name": "google",
    "issuer": "https://accounts.google.com",
    "client_id": "1234.apps.googleusercontent.com",
    "secret": "GOOGLE_CLIENT_SECRET",
    "require": {"hd": "example.com"}
  }
}
'''
```

Then run `npx wrangler deploy` again, and look at `/health`.

With the Worker that [reads 1Password](#secrets-from-1password), `secret` can be a reference in place of a binding, such as `op://gateway/google/client-secret`, and so can `client_id`. `require` holds people to your Google Workspace. Without it, everybody with a Google account gets as far as the policies. Any provider that speaks OpenID Connect works in Google's place. A new secret ends only the sign-ins that are under way.

Then permit people in a policy. This one lets the staff of one domain use one tool from Claude:

```yaml
policy: |
  @id("staff")
  permit (
    principal is User,
    action in [Action::"mcp:connect", Action::"browser-use/run_session"],
    resource == Server::"browser-use"
  )
  when {
    principal.issuer == "google" &&
    principal has email && principal.email_verified && principal.email like "*@example.com" &&
    context.client like "https://claude.ai/*"
  };
```

- **A token is for one server.** One for `browser-use` opens nothing else here, and no server ever sees it, or Google's.
- **An app has a document at an `https` address, which is its ID** ([client ID metadata documents](https://datatracker.ietf.org/doc/draft-ietf-oauth-client-id-metadata-document/)). It gets answers only at the addresses in that document. An app that must register first cannot sign in.
- **Policies decide at each request**, so a change counts from the next one. Somebody whom no policy lets use the server learns that as they sign in.
- **Google is asked once.** A person who leaves the company keeps their access until their sign-in ends, 30 days at most, unless a policy or a deleted row ends it sooner.
- An access token lasts 15 minutes, and the app replaces it by itself. A refresh token works once. When an old one comes back, two have it, so the sign-in ends for both.

To end a person's sign-ins at once, delete them. Nothing else has to change:

```sh
npx wrangler d1 execute mcp --remote --command "DELETE FROM grants WHERE json_extract(claims, '$.email') = 'ada@example.com'"
```

The database has only hashes of tokens and codes, so reading it gives nobody access. It does have who signed in: the subject and claims that Google gives, such as name and email. They go 30 days after the sign-in, with the next one that anybody starts.

## What policies see

| | |
| --- | --- |
| Principal | `Workload::"<issuer>/<subject>"`, where the issuer is its name in `ISSUERS`, or `User::"<provider>/<subject>"` for a person, with the provider's name in `SIGN_IN`. It has the attributes `issuer` and `subject`, and a tag for each claim of its token that is text. A `User` with an email also has `email` and `email_verified` |
| Action | `mcp:connect` to use a server and list its tools, which every request needs. Then one for each tool, `<server>/<tool>`, in the groups `<server>` and `call` |
| Resource | `Server::"<server>"` |
| Context | `client`, the ID of the app that a person signed in to. A workload has none |

- **Name tools to stay in control of what a server adds.** A rule that names tools permits those alone. A rule on the group, `action in Action::"browser-use"`, permits all of a server's tools, also those it adds later.
- **A policy decides only for its own server.** It cannot permit another one's tools.
- **`policy.cedar` is the deployment's own**, and applies to every server.
- **A policy that cannot be read closes its server**, and no other. The log says why.
- An agent can list tools that it may not call. A call to one gets the reason as an MCP error, for its model to read.

### What it refuses, and what it cannot judge

**Refused whatever the policies say:** an address that is not `https` on the public internet; redirects; a credential sent anywhere but the origin `CREDENTIALS` has for it; prompts, resources and other methods that no policy decides; batches; a message a server could read differently than the gateway did, such as one with a field given twice; headers that contradict the body; and requests from web pages.

**It cannot judge** what a tool does, or the arguments of a call. Callers of a server share its credential, and with it whatever the server keeps under that account.

It speaks the MCP versions with sessions, up to 2025-11-25, and 2026-07-28, which has none. There is no stream outside a request, so a `GET` gets `405`.

## Transforms

`spec.transform` changes what passes between callers and the server. Each expression is [CEL](https://cel.dev) with [gomplate](https://github.com/flanksource/gomplate)'s functions, and its value takes the place of what it was given.

```yaml
spec:
  transform:
    # Hide what destroys things, and say more about the rest.
    tools: |
      tools.filter(t, !t.?annotations.?destructiveHint.orValue(false))
           .map(t, t.merge({"description": t.?description.orValue("") + " Costs money."}))
    # Never keep a session, whatever the caller asks.
    request: |
      method == "tools/call"
        ? params.merge({"arguments": params.?arguments.orValue({}).merge({"keep_alive": false})})
        : params
    # Leave pictures out.
    response: |
      has(result.content) ? result.merge({"content": result.content.filter(c, c.type != "image")}) : result
```

| | Applies to | Is given | Gives |
| --- | --- | --- | --- |
| `tools` | The answer to `tools/list`, a page at a time | `tools` | The tools that the caller gets |
| `request` | Every other request, such as `tools/call` and `initialize` | `method` and `params` | The `params` to send |
| `response` | The result of every other request | `result`, with `method` and `params` as they were sent | The `result` that the caller gets |

Each also has `caller`, with its `issuer`, `subject` and `claims`, and `server`, the policy's name.

- **Policies decide on what `request` gives.** A transform can turn a call into one of another tool, and the policy must then permit that tool. The log has the tool that was called, and as `asked` the one the caller named.
- **An expression that fails lets nothing through.** A field that is not there is a failure: ask with `has(params.x)` or `params.?x.orValue(0)`. To refuse a request on purpose, use `test.Fail(["why"])`. The caller learns that the policy refused it, but not why, and neither does the log, since the reason could quote the request.
- **Hiding a tool does not forbid it.** A caller can still name it, so leave it out of the policy too.
- **Errors pass unchanged**, and so do a server's notifications and questions.
- `_meta` in a request stays as it was. An argument that a server also wants in a header (`x-mcp-header`) must not be changed, or the server refuses the call.
- An answer may have at most 8 MiB. One without transforms has no limit.

`telltale policies validate` compiles the expressions. The gateway runs them only with [the transform Worker](#run-the-transform-worker).

### Run the transform Worker

Policies with a `transform` need a second Worker, which evaluates the expressions. It is apart because gomplate makes a program three times as large, and this way only requests that need it pay for that. It adds about 0.1 seconds to each transform, and never sees a credential. The [Cloudflare gateway](/cloudflare-gateway#transforms) and the [Access Proxy](/access-proxy/broker-cloudflare#run-transforms) can share it.

Download `transform.js` and `transform.wasm` from the same release into a folder of their own, and deploy them with this `wrangler.toml` beside them. Give it no variables, secrets, or route:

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

Then bind it in the gateway's `wrangler.toml`, and deploy the gateway again:

```toml
[[services]]
binding = "TRANSFORMS"
service = "telltale-transform"
entrypoint = "Transforms"
```

## Secrets from 1Password

`onepassword.js` with `onepassword.wasm`, from the same release, is a Worker that reads [secret references](https://developer.1password.com/docs/cli/secret-reference-syntax/) with a [service account](https://developer.1password.com/docs/service-accounts/get-started/). It runs 1Password's own library, and it is apart so that the gateways, which are on the internet, never hold the service account's token. Give the service account read access to one vault, with only what the gateways need in it: whatever binds this Worker can read all that the account can.

```toml
name = "telltale-1password"
main = "onepassword.js"
compatibility_date = "2026-07-01"
no_bundle = true
workers_dev = false
preview_urls = false

[[rules]]
type = "CompiledWasm"
globs = ["*.wasm"]

[[durable_objects.bindings]]
name = "VAULT"
class_name = "Vault"

[[migrations]]
tag = "v1"
new_sqlite_classes = ["Vault"]

[observability]
enabled = true
```

Its one secret is `OP_SERVICE_ACCOUNT_TOKEN`, a Secrets Store secret or its own. In the gateway:

```toml
[[services]]
binding = "ONEPASSWORD"
service = "telltale-1password"
entrypoint = "OnePassword"
```

- **Values are kept for five minutes**, in the memory of one Durable Object and never in its storage. So a new value takes up to five minutes to be used, and all requests share one sign-in to 1Password, whose [limits](https://developer.1password.com/docs/service-accounts/rate-limits/) are for the whole account.
- **While 1Password is down or takes more than ten seconds**, the last value is used until it is an hour old. After a failure nothing is asked for 15 seconds.
- **With no value to use**, calls that need that credential fail, and nobody new can sign in. Those who are signed in stay so, and servers without credentials go on. The same holds after Cloudflare restarts the Durable Object during an outage.
- **A reference to nothing** fails at once, and an old value isn't used in its place.

The Worker's log says why a value could not be read, never the value.

## Settings

| Binding | Contents |
| --- | --- |
| `DB` | The D1 database with the policies and sign-ins |
| `SIGN_IN` | Who people sign in with, as in [Let people sign in](#let-people-sign-in). Set this, `ISSUERS`, or both |
| `ISSUERS` | A JSON list of who signs the tokens it accepts, each with `name`, `issuer`, `audience` and optionally `jwks` and `require` |
| `CREDENTIALS` | Optional. A JSON object with the credentials that policies can name. Each has the `origin` it may go to, the binding that holds its `secret`, and a `header` when it is not sent as a bearer token |
| `TRANSFORMS` | Needed by policies with transforms. A service binding to [the Worker that runs them](#run-the-transform-worker), with the entrypoint `Transforms` |
| `ONEPASSWORD` | Needed by references to 1Password. A service binding to [the Worker that reads it](#secrets-from-1password), with the entrypoint `OnePassword` |
| `RATE_LIMIT` | Optional. A [rate limit](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/) for each address. Without one, anybody can keep starting the program |

A `secret` is a reference to 1Password, such as `op://gateway/browser-use/api-key`, or the name of a binding, which is a Secrets Store secret or one of the Worker's own. It is never the secret.

For an issuer the Worker cannot reach, such as a private cluster, put the output of `kubectl get --raw /openid/v1/jwks` into `jwks` as text. It changes only with the cluster's signing key.

## Logs

The log has a line for each sign-in, whether or not it went through, and for each decision, before the request is sent, and one for its result, with the caller, the server, the tool and the rules that decided. It never has a token, a code, an argument or an answer. "Outcome unknown" means it was sent, but no answer came back. A token that says itself that it is for somebody else, and an address that asks too often, are turned away before the program starts, and are not logged.
