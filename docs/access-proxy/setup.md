---
description: Sign in to an access broker, ask for a role, and use it from your computer.
---

# Set up your computer

Sign in to an access broker, ask for a role and use it. You need [`telltale`](/install), the address of your broker and an account that a policy names. Whoever runs the broker can tell you the address.

If you run brokers, or want to try one, this isn't the page:

- [Give access with your first broker](/tutorials/first-broker) goes from nothing to a working grant.
- [Run a broker](/access-proxy/broker) covers brokers on Cloudflare and Kubernetes, and how to end what somebody else has.
- [Write a policy](/access-policies#write-a-policy) says who can have which role.

## Sign in

```sh
telltale access login --broker https://access.example.com
```

After the first time, `telltale access login` is enough. Your browser opens Google's sign-in. A sign-in lasts up to 12 hours and belongs to this device.

Roles that need a second factor or another person's approval can't be used yet. A request for one, with the approval `self-2fa` or `two-man`, ends after 30 minutes without a grant.

## Ask for access

List the roles you can have, then ask for one. This uses the policy of the [Kubernetes guide](/access-proxy/kubernetes).

```sh
telltale access list
telltale access request inspect-orders --access install --duration 20m --reason "Trace order 1042"
```

Every role except an `auto` one needs a reason. You see the grant and when it ends. `request` warns you if the grant [opens nothing yet](/access-proxy/concepts#what-works-today).

## Use it

With `install`, one command gets the credential:

```sh
telltale access exec inspect-orders -- kubectl logs deployment/checkout -n orders
```

`telltale access types` shows what a command gets for each upstream.

### Through the gateway

With `remote-proxy`, the secret stays in the [access gateway](/access-proxy/gateway). `exec` works the same way, but the command gets an address on your machine and a key that works only there. Telltale passes its requests on to the gateway, and gets new tokens for as long as the grant lasts, so a coding agent can run for hours.

```sh
telltale access request writing-assistant --duration 45m --reason "Compare release notes"
telltale access exec writing-assistant -- claude
```

### Several roles at once

Name several roles to ask for them together, and to use them in one command.

```sh
telltale access request inspect-orders inventory-cli --access install --duration 15m --reason "Compare order 1042 with the inventory"
telltale access exec inspect-orders inventory-cli -- ./compare.sh
```

Each role is a grant of its own, with the same reason and duration. If one of them does not exist or does not allow what you ask for, `request` asks for none. After that, one can still be refused while the others are granted. `exec` runs nothing unless you have them all.

| Upstream | Two roles in one command |
| --- | --- |
| Kubernetes | One kubeconfig with a context for each role, under the role's name. The first role that you name is the current one |
| AWS | A profile for each role, under the role's name, and no default. Use `--profile` or `AWS_PROFILE` |
| MCP, HTTP and OpenID Connect | A name for each, such as `--variable invoice-reader=BILLING` |
| GitHub, Google Cloud, Anthropic, OpenAI and Cloudflare | Not possible, since their tools read one variable. Use one role that covers what you need |

### Local proxy

The access `local-proxy` isn't available yet. A grant for it opens nothing.

## Give it back

Access ends by itself. To end it sooner:

```sh
telltale access status
telltale access revoke inspect-orders
```

This ends every grant and request that you have of the role.

## Give a CI job access

A job exchanges the token that GitHub signs for it for one from the broker, so the repository stores no secret. Write a policy with `callers: workloads` that names the repository and branch, such as the ones in the [OpenAI](/access-proxy/openai) and [Cloudflare](/access-proxy/cloudflare) guides.

The commands above are for people only. A job calls the [broker's API](https://github.com/flanksource/telltale/blob/main/pkg/access/broker/api/api.go) itself. This step of a GitHub Actions job needs the permission `id-token: write`:

```sh
broker=https://access.example.com
identity=$(curl -sf -H "Authorization: Bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=$broker" | jq -r .value)
grant=$(curl -sf "$broker/access/grants" -H "Authorization: Bearer $identity" --json '{"policy": "openai-access", "role": "index-docs", "minutes": 15}' | jq -r .id)
made=$(curl -sf -X POST "$broker/access/grants/$grant/credential" -H "Authorization: Bearer $identity")
```

For a role with `remote-proxy`, `made` has the credential under the name of its upstream, as in the policy. Here `openai.address` is the address of the role on the gateway, and `openai.token` is what to send there as a bearer token. The token lasts up to 15 minutes. Repeat the last call for a new one, with a new token from GitHub if the first has expired.

## When something fails

| What you see | What to do |
| --- | --- |
| `this device is not signed in` | Run `telltale access login`, with `--broker` the first time |
| `there is no role "…" for you` | `telltale access list` shows the roles you can have. Ask whoever writes the policies |
| `you do not have the role … now` | Your grant is over, or you never asked. Run `telltale access request` |
| `you asked for … on another device` | A grant works only on the device that asked for it. Ask again on this one |
| `the role … has changed since you asked for it` | Somebody changed the policy. Ask again |

## Other proxies

These work without a broker and have their own configuration.

| Goal | Guide |
| --- | --- |
| Swap a placeholder for a credential on a program's HTTP requests | [Give access without credentials](/proxies/credentials) |
| Open MCP tools to people or workloads | [MCP gateway](/mcp-gateway) |
| Deploy to Cloudflare from GitHub Actions | [Cloudflare gateway](/cloudflare-gateway) |
