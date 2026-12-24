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
  principals:
    - {provider: k8s, subject: "system:serviceaccount:agents:coder"}
  rules:
    - name: read
      endpoints: [github]
      actions: ["example-org/*:read"]
    - name: open-pull-requests
      endpoints: [github]
      actions: ["example-org/*:pulls/create"]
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

An endpoint connects a server to a connection. The connection's type decides the server, unless it has its own URL, and how a request is described in a rule.

| Connection type | Placeholder goes in | Describes a request as |
| --- | --- | --- |
| `github` | `Authorization` | A repository, `user`, `gist`, `org:<name>` or `graphql`, with `read`, `write` or a GitHub operation such as `pulls/create` |
| `anthropic` | `X-Api-Key` | `model/<name>`, with `call`, or `ai`, with `read` |
| `openai` | `Authorization` | The same as `anthropic` |
| `http` | `Authorization` | The path, with `read`, `write` or a method such as `POST` |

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

`auth.mode: oidc` requires every caller to present a token that its platform issued, such as a Kubernetes service account token. Telltale checks its signature, issuer, audience and expiry. List several issuers to accept tokens from each.

Endpoints need this. **Without it, no policy matches and every request to an endpoint gets a `403`**, even on your own machine. An endpoint that other machines can reach is refused at the start.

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

- **Callers:** all fields of one principal must match. A policy applies if any of its principals does.
- **Rules:** nothing is allowed until a rule permits it. A rule with `effect: forbid` always wins.
- **Actions** are `<what>:<how>`. `*` matches within one part of a path, and `**` matches across parts. The type's own name covers everything, such as `github:read`, `ai:call` or `http:*`.

| Action | Allows |
| --- | --- |
| `example-org/*:read` | Reading any repository of `example-org` |
| `example-org/storefront:pulls/create` | Opening pull requests in one repository |
| `graphql:read` | GraphQL queries, but not changes. It isn't limited to a repository |
| `model/claude-*:call` | Calling models whose name starts with `claude-` |
| `v1/orders/**:GET` | `GET` on anything under `/v1/orders` of an `http` connection |

## Change requests and responses

`spec.transform` changes what passes between a policy's callers and the endpoints that its rules name. Each expression is [CEL](https://cel.dev) with [gomplate](https://github.com/flanksource/gomplate)'s functions, and its value takes the place of the request or response.

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: EgressPolicy
metadata: {name: assistants}
spec:
  definitionRef: agent-egress
  principals:
    - {provider: k8s, subject: "system:serviceaccount:agents:*"}
  rules:
    - endpoints: [claude]
      actions: ["model/claude-haiku-*:call"]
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
| `request` | `method`, `scheme`, `host`, `path`, `query`, `headers` and `body`. In `response`, it is the request that was sent, without its body |
| `response` | `status`, `headers` and `body` |
| `caller` | `issuer`, `subject` and `claims`. Empty when the proxy doesn't identify callers |
| `endpoint` | The endpoint's name. Empty when no endpoint routes the request |

- **The rules decide on what `request` gives.** A transform can't reach anything that they don't permit, or another endpoint. `scheme` and `host` can't be changed.
- **An expression that fails lets nothing through.** The caller gets a `403` for a request and a `502` for a response. A field that isn't there is a failure: ask with `has(request.body)`, or `request.query.?page.orValue("1")`. To refuse a request on purpose, use `test.Fail(["why"])`. The recording says which expression failed, but not on what.
- **Give a whole request or response.** Start from the one that you were given, with `merge` or `omit`. A header or query parameter that is missing, or `null`, is removed.
- **Names of headers are in lowercase.** A header or query parameter that is there more than once is a list.
- **Credentials stay out of sight.** The headers that recordings blank, such as `Authorization`, cookies and `X-Api-Key`, are neither given nor accepted. They pass unchanged, and Telltale adds the real credential last.
- **Several policies can apply.** Every policy for the caller that names the endpoint takes part, whichever one permits the request. They change requests in the order of their names, and responses in reverse.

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

Each request is recorded with the caller, the decision and the rule that made it, and with the placeholder instead of the credential. The caller gets the reason too:

```text
403  telltale-proxy: example-org/storefront:repos/delete is not permitted to this caller by any EgressPolicy rule for github (default deny)
```

| Status | Meaning |
| --- | --- |
| `403` | No rule permits it, a rule forbids it, a transform refuses it, or the placeholder was in the wrong place |
| `407` | The caller's token is missing, wrong or expired. Reconnect with a new one |

To let GitHub Actions deploy to Cloudflare in this way, use the [Cloudflare gateway](/cloudflare-gateway). To give agents an MCP server without its credential, use the [MCP gateway](https://github.com/flanksource/telltale/blob/main/gateway/MCP.md).
