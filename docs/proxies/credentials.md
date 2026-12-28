---
description: Let a program use GitHub, AI services, and other APIs with a placeholder, under policies that say who can do what.
---

# Give access without credentials

The HTTP proxy can sign in on a program's behalf. The program holds only a placeholder. Telltale swaps it for the real credential, if a policy allows the request. This suits AI agents and other programs that you don't want to trust with a token.

```text
program
 │  sends the placeholder
 ▼
Telltale ── who is asking? is it allowed? ── no ─► 403
 │  yes: swaps in the real credential
 ▼
api.github.com
```

:::warning
This protects credentials. It isn't a firewall: requests to servers that no endpoint covers go through as they are, without a credential. To limit where a program can connect, use your network's own rules.
:::

## Set it up

This definition lets one Kubernetes service account read an organization's repositories and open pull requests in them. Save it as `agent-egress.yaml`:

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: TraceDefinition
metadata: {name: agent-egress}
spec:
  proxy:
    http:
      - name: egress
        mode: mitm
        listen: 0.0.0.0:18080
        ca: {cert: ./ca.pem, key: ./ca-key.pem}
        tls: true
        auth:
          mode: oidc
          oidc:
            - name: k8s
              issuer: https://kubernetes.default.svc.cluster.local
              audience: telltale
        endpoints:
          - name: github
            connection: connection://github
            placeholder: ghp_placeholder_for_agents
---
apiVersion: telltale.flanksource.com/v1alpha1
kind: EgressPolicy
metadata: {name: pr-agent}
spec:
  definitionRef: agent-egress
  endpoints: [github]
  policy: |
    @id("read-and-open-pull-requests")
    permit (
      principal == Workload::"k8s/system:serviceaccount:agents:coder",
      action in [Action::"read", Action::"github:pulls/create"],
      resource is Repository in Organization::"example-org"
    );
```

Check it, then start it. Without a command, it runs until you stop it.

```sh
telltale definitions validate ./agent-egress.yaml
telltale run --definition ./agent-egress.yaml
```

The definition needs a [connection](/concepts/connections) named `github`. The program that uses the proxy needs three things: the proxy's address with its own token, the certificate, and the placeholder.

```sh
export HTTPS_PROXY="https://agent:$(cat /var/run/secrets/tokens/telltale)@telltale:18080"
export SSL_CERT_FILE=/etc/telltale/ca.pem
export GH_TOKEN=ghp_placeholder_for_agents
```

The name before the token can be anything. With `tls: true` the token is encrypted on its way to the proxy. Your client must support `https://` proxies. Without `tls`, use an `http://` address, and only on a network that you trust.

## Endpoints

An endpoint connects a server to a connection. The connection's type decides the server, unless it has its own URL, and what a policy calls its requests.

| Connection type | Placeholder goes in | Resources | Actions |
| --- | --- | --- | --- |
| `github` | `Authorization` | `Repository::"owner/name"`, in `Organization::"owner"`. `Organization` itself. `GitHub::"user"`, `"gists"`, `"graphql"`, and `"other"` | `github:` and GitHub's name for the operation, such as `github:pulls/create`, in the group `github:pulls`. `github:graphql/query` and `github:graphql/mutation`. `github:POST` and the like for an operation that Telltale doesn't know |
| `anthropic` | `X-Api-Key` | `Model::"claude-haiku-5"`, in `AI::"anthropic"`, which is everything else | `anthropic:call`, `read`, `write`, and `delete` |
| `openai` | `Authorization` | The same, in `AI::"openai"` | `openai:call` and so on |
| `http` | `Authorization` | `Path::"/v1/orders"`, below the connection's address | `http:GET` and the other methods |

Names on GitHub are in lowercase, however a program spells them.

For examples, see [AI services](/proxies/ai#give-an-agent-access-without-the-api-key) and [Kubernetes](/proxies/kubernetes#give-a-program-access-without-its-credentials), which uses an `http` connection. AWS [isn't supported](/proxies/aws#credentials).

The server must use `https`. Credentials are read when the proxy starts, so restart it after you change a connection.

Choose when the credential is added with `inject.mode`:

| Mode | Adds the credential to |
| --- | --- |
| `placeholder` (default) | Requests that carry the placeholder |
| `add` | Those, and requests with no credential |
| `replace` | Every request, in place of whatever it carries |

A placeholder found anywhere else is refused: in a URL, a body, another header, or a request to another server. That stops a program from being tricked into sending it somewhere to be swapped.

### Limit the credential itself

With a GitHub App connection, Telltale creates short-lived tokens. `scope` limits what they can reach, so GitHub refuses the rest too:

```yaml
endpoints:
  - name: github
    connection: connection://github-app
    placeholder: ghs_placeholder_for_agents
    scope:
      repositories: [storefront]   # without the owner
      permissions: {contents: read, issues: write}
```

## Identify callers

`auth.mode: oidc` requires every caller to present a token that its platform issued, such as a Kubernetes service account token. Telltale checks its signature, issuer, audience, and expiry. List several issuers to accept tokens from each.

Endpoints need this. **Without it, every request to an endpoint gets a `403`**, even on your own machine. An endpoint that other machines can reach is refused at the start.

For an issuer that anyone can get a token from, such as GitHub Actions, add `require` to accept only your organization's:

```yaml
oidc:
  - name: github-actions
    issuer: https://token.actions.githubusercontent.com
    audience: telltale
    require: {repository_owner_id: "123456"}
```

## Policies

An `EgressPolicy` says which callers can do what. Put it in the same file as the definition, in `.telltale/policies/<name>.yaml`, in `~/.config/telltale/policies/<name>.yaml`, or pass it with `--policy`.

`endpoints` names the endpoints it is for, and `policy` has its rules in [Cedar](https://docs.cedarpolicy.com/). This one lets agents use small models, and stops everybody from deleting:

```yaml
endpoints: [claude, github]
policy: |
  @id("small-models")
  permit (principal, action == Action::"anthropic:call", resource is Model)
  when { principal.issuer == "k8s" && resource.name like "claude-haiku-*" };

  @id("no-deleting")
  forbid (principal, action in Action::"delete", resource);
```

- **Nothing is allowed until a rule permits it**, and a `forbid` of any policy for the endpoint always wins.
- **Every rule needs an `@id`.** Recordings name the rules that decided, as `<policy>/<id>`.
- **Every action is also in `read`, `write`, `delete`, or `call`**, whatever the endpoint. A permit for `write` doesn't include `delete`.

| In a rule | Means |
| --- | --- |
| `principal` | `Workload::"<issuer>/<subject>"`, with the issuer's name in `auth.oidc`. An issuer without a name is its address, escaped: `https:%2F%2Fissuer.example.com` |
| `principal.issuer`, `principal.subject` | The two on their own, for `like "system:serviceaccount:agents:*"` |
| `principal.groups` | The token's groups. Ask first: `principal has groups && principal.groups.contains("eng")` |
| `principal.getTag("repository")` | A claim that is text. Ask first: `principal.hasTag("repository")` |
| `resource.name` | A model's name, when the rule says `resource is Model` |
| `context.endpoint`, `context.method`, `context.path` | The endpoint's name, and the request's method and path below the connection's address |

In `like`, `*` matches any characters, also `/`.

### Check your policies

| Command | Does |
| --- | --- |
| `telltale policies list` | Lists the policies in effect, with the file of each |
| `telltale policies get pr-agent` | Shows one of them. Add `--format yaml` to see it as YAML |
| `telltale policies validate ./policies` | Checks a file or a folder that holds only policies |
| `telltale definitions validate ./agent-egress.yaml --policy ./policies` | Checks a definition with the policies in its own file, those in the folder, and those in effect |
| `telltale policies crd` | Prints the Kubernetes CustomResourceDefinition for `EgressPolicy` |

The first two read `.telltale/policies`, then `~/.config/telltale/policies`. They don't show a policy that is in a definition's file. `policies validate` refuses such a file, so check it with `definitions validate`.

Telltale checks the rules when it starts, too. It refuses one that could never apply: an action that doesn't exist, a field that isn't there, a claim read without asking for it, or a repository in capitals.

## Change requests and responses

`spec.transform` changes what passes through a policy's endpoints, for every caller. To change it for some, test `caller` in the expression. Each expression is in the [Common Expression Language (CEL)](https://cel.dev), with [gomplate](https://github.com/flanksource/gomplate)'s functions, and its value takes the place of the request or response.

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: EgressPolicy
metadata: {name: assistants}
spec:
  definitionRef: agent-egress
  endpoints: [claude]
  policy: |
    @id("small-models")
    permit (principal, action == Action::"anthropic:call", resource is Model)
    when { principal.subject like "system:serviceaccount:agents:*" && resource.name like "claude-haiku-*" };
  transform:
    # Use the small model, whatever the caller asks for.
    request: |
      has(request.body) ? request.merge({"body": request.body.merge({"model": "claude-haiku-5"})}) : request
    # Say who asked, to whoever reads the answer.
    response: |
      response.merge({"headers": response.headers.merge({"x-asked-by": caller.subject})})
```

| Variable | Contents |
| --- | --- |
| `request` | `method`, `scheme`, `host`, `path`, `query`, `headers`, and `body`. In `response`, it is the request that was sent, without its body |
| `response` | `status`, `headers`, and `body` |
| `caller` | `issuer`, `subject`, and `claims`. Empty when the proxy doesn't identify callers |
| `endpoint` | The endpoint's name. Empty when no endpoint routes the request |

- **The rules decide on what `request` gives.** A transform can't reach anything that they don't permit, or another endpoint. `scheme` and `host` can't be changed.
- **An expression that fails lets nothing through.** The caller gets a `403` for a request and a `502` for a response. A field that isn't there is a failure: ask with `has(request.body)`, or `request.query.?page.orValue("1")`. To refuse a request on purpose, use `test.Fail(["why"])`. The recording says which expression failed, but not on what.
- **Give a whole request or response.** Start from the one that you were given, with `merge` or `omit`. A header or query parameter that is missing, or `null`, is removed.
- **Names of headers are in lowercase.** A header or query parameter that is there more than once is a list.
- **Credentials stay out of sight.** The headers that recordings blank, such as `Authorization`, cookies, and `X-Api-Key`, are neither given nor accepted. They pass unchanged, and Telltale adds the real credential last.
- **Several policies can apply.** Every policy for the endpoint takes part, whichever one permits the request. They change requests in the order of their names, and responses in reverse.

### Bodies

`body` is an object or a list for JSON, and text for other text. Some bodies are not read. They pass unchanged, and `unread` says why:

| `unread` | Body |
| --- | --- |
| `stream` | It may never end: events, such as an AI service's streamed answer, a Kubernetes watch, a log that is followed, or a WebSocket |
| `binary` | It isn't text |
| `encoded` | It is compressed. Telltale asks servers for responses that it can read |
| `large` | It is over 8 MiB |

An expression that reads `body` therefore fails on these, so nothing gets past it unread. To let them through, check `has(response.body)` first.

:::warning
A changed body breaks a signature over it, as [AWS](/proxies/aws) requests and webhooks have.
:::

### Without endpoints

A proxy can have a `transform` of its own, for the requests that no endpoint routes. It needs `mode: mitm`, and applies to the servers that `hosts` includes:

```yaml
spec:
  proxy:
    http:
      - mode: mitm
        hosts: [api.example.com]
        transform:
          request: |
            request.merge({"headers": request.headers.merge({"x-team": "platform"})})
```

`telltale definitions validate` compiles the expressions of both, and `telltale policies validate` those of a policy.

The recording has what the client sent and what it got.

## See what was decided

Each request is recorded with the caller, the decision, and the rule that made it, and with the placeholder instead of the credential. The caller gets the reason too:

```text
403  telltale-proxy: github:repos/delete on example-org/storefront is not permitted to this caller by any EgressPolicy for github (default deny)
```

| Status | Meaning |
| --- | --- |
| `403` | No rule permits it, a rule forbids it, a transform refuses it, or the placeholder was in the wrong place |
| `407` | The caller's token is missing, wrong, or expired. Reconnect with a new one |

To let GitHub Actions deploy to Cloudflare in this way, use the [Cloudflare gateway](/cloudflare-gateway). To give agents a Model Context Protocol (MCP) server without its credential, use the [MCP gateway](/mcp-gateway).
