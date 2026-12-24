# MCP gateway

A Worker that stands between agents and MCP servers. An agent sends the token its platform signed for it. The gateway checks it, asks [Cedar](https://www.cedarpolicy.com), and sends what is permitted on with the server's real credential, which the agent never sees.

An `EgressPolicy` opens a server: its address, its credential and who may use which tools are one document. Writing it to the gateway's database opens the server at `/<name>/mcp` for the next request, and deleting it closes the server. Neither needs a deployment.

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: EgressPolicy
metadata: {name: browser-use}
spec:
  mcp:
    url: https://api.browser-use.com/v3/mcp
    credential: browser-use
  cedar: |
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

```sh
telltale policies validate browser-use.yaml
printf "INSERT OR REPLACE INTO egress_policies (name, document) VALUES ('browser-use', '%s');" "$(sed "s/'/''/g" browser-use.yaml)" > add.sql
npx wrangler d1 execute mcp --remote --file add.sql
```

An agent connects to `https://mcp.example.com/browser-use/mcp` with its token as `Authorization: Bearer`.

It is `pkg/proxy/mcp`, compiled from Go. `src/mcp.mjs` starts it for each request, after turning away tokens that say themselves that they are for someone else.

## What policies see

| | |
| --- | --- |
| Principal | `Workload::"<issuer>/<subject>"`, where the issuer is its name in `ISSUERS`. It has the attributes `issuer` and `subject`, and a tag for each claim of its token that is text |
| Action | `mcp:connect` to use a server and list its tools, which every request needs. Then one for each tool, `<server>/<tool>` |
| Resource | `Server::"<server>"` |

- **Name tools to stay in control of what a server adds.** A rule that names tools permits those alone. A rule on the group, `action in Action::"browser-use"`, permits all of a server's tools, also those it adds later.
- **A policy decides only for its own server.** It cannot permit another one's tools.
- **`policy.cedar` is the deployment's own**, and applies to every server. What it forbids stays forbidden, whatever a server's policy says.
- **A policy that cannot be read closes its server**, and no other. The log says why.
- An agent can list tools that it may not call. A call to one gets the reason as an MCP error, for its model to read.

Whoever can write to the database can open servers, so give that to as few as may change `policy.cedar`.

**Refused whatever the policies say:** an address that is not `https` on the public internet; redirects; a credential sent anywhere but the origin `CREDENTIALS` has for it; prompts, resources and other methods that no policy decides; batches; a message a server could read differently than the gateway did, such as one with a field given twice; headers that contradict the body; and requests from web pages.

**It cannot judge** what a tool does, or the arguments of a call. Callers of a server share its credential, and with it whatever the server keeps under that account.

It speaks the MCP versions with sessions, up to 2025-11-25, and 2026-07-28, which has none. There is no stream outside a request, so a `GET` gets `405`.

## Deploying

A release holds `mcp.js`, `mcp.wasm` and `mcp.sql`. Deploy `mcp.js` without bundling, with `mcp.wasm` and your `policy.cedar` beside it as modules, as its own Worker: it should share nothing with the [Cloudflare gateway](README.md), which holds a token that can deploy. Create the table in `mcp.sql` first.

| Binding | Contents |
| --- | --- |
| `DB` | The D1 database with the policies |
| `ISSUERS` | A JSON list of who signs the tokens it accepts, each with `name`, `issuer`, `audience` and optionally `jwks` and `require` |
| `CREDENTIALS` | Optional. A JSON object with the credentials that policies can name. Each has the `origin` it may go to, the binding that holds its `secret`, and a `header` when it is not sent as a bearer token |
| `RATE_LIMIT` | Optional. A [rate limit](https://developers.cloudflare.com/workers/runtime-apis/bindings/rate-limit/) for each address. Without one, anybody can keep starting the program |

The binding of a secret is a Secrets Store secret or one of the Worker's own.

```json
{
  "ISSUERS": [{
    "name": "github",
    "issuer": "https://token.actions.githubusercontent.com",
    "audience": "https://mcp.example.com",
    "jwks": "https://token.actions.githubusercontent.com/.well-known/jwks",
    "require": {"repository_owner_id": "123456"}
  }],
  "CREDENTIALS": {
    "browser-use": {"origin": "https://api.browser-use.com", "secret": "BROWSER_USE_API_KEY"}
  }
}
```

Anybody can get a GitHub token for any audience, so always `require` your organization. For an issuer the Worker cannot reach, such as a private cluster, put the output of `kubectl get --raw /openid/v1/jwks` into `jwks` as text. It changes only with the cluster's signing key.

`GET /health` answers 200 once the policy loads, the database answers and every credential can be read. It does not try them.

**The log** has a line for each decision, before the request is sent, and one for its result, with the caller, the server, the tool and the rules that decided. It never has a token, an argument or an answer. "Outcome unknown" means it was sent, but no answer came back. What `src/mcp.mjs` turns away is not logged.
