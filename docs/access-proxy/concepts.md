# Access Proxy concepts

Consider an engineer investigating a failed order. They need to read logs in two namespaces for 30 minutes. They sign in, ask for the role and keep using `kubectl`. They never hold a credential for the cluster.

This page describes the whole design. Not all of it is available yet: see [what works today](#what-works-today).

## The parts

```text
person ── Google sign-in ──┐
CI job ── OIDC token ──────┤
                           ▼
                     access broker
           policy · approvals · record of grants
              │                       │
              ▼                       ▼
      remote or local proxy     the person's own account
              │
              ▼
   GitHub, AWS, Kubernetes, MCP …
```

| Part | What it does |
| --- | --- |
| Broker | Checks policies, collects approvals, records grants and signs short-lived tokens. It is the only part that can issue a credential or change an account |
| Remote proxy | A gateway that adds the credential to requests. The credential is never on a laptop |
| Laptop agent | Runs the local proxy and keeps its credentials in memory, never on disk |

The broker is an OpenID Connect issuer. AWS, Google Cloud and Kubernetes trust its signature, so it stores no cloud keys. Upstreams that need a stored secret, such as an AI service's API key, are reached only through a remote proxy.

## What works today

| | Available | Not available yet |
| --- | --- | --- |
| Approval | `auto` and `self` | `self-2fa`, `two-man` and emergencies. They need passkeys, the approval page and its notices. A request for such a role waits until it ends after 30 minutes |
| `install` | AWS, Kubernetes, GitHub Apps, Google Cloud service accounts and OpenID Connect | |
| `remote-proxy` | Anthropic, OpenAI, Cloudflare, MCP and HTTP, if the broker has a [gateway](https://github.com/flanksource/telltale/blob/main/gateway/ACCESS.md#the-access-gateway) | GitHub, AWS and Google Cloud |
| Other delivery | | `local-proxy`, `install-auto`, and changes to a person's own account |

A grant for something that is not available is recorded, but opens nothing, and `telltale access request` warns of it. `telltale access types` lists what a command gets for each upstream. The broker, its policies, the record of grants and revocation work as described here.

## From a caller to a request

1. **Identify the caller.** A person signs in with Google. A workload presents the token its platform signed, such as a GitHub Actions job's. A policy is for one of these caller types.
2. **Find eligible roles.** The caller must match a principal in the policy. Every matching caller can see all its roles. Put roles with different audiences in separate policies.
3. **Ask for a role.** A role describes one upstream and its scope. For the engineer, that could be the Kubernetes role `log-reader` in `orders` and `payments`. The name of the role in the policy is independent of its name upstream.
4. **Decide the grant.** A grant is a time-limited use of that role. The requested duration and delivery method must fit the role. The role may need a reason, a second factor or another person. Cedar can narrow the decision further.
5. **Deliver access.** A proxy adds credentials as requests pass through it. An installed credential lets the tool call the upstream directly. A personal account grant changes the account's permissions without delivering a credential.
6. **End it.** Credentials are shorter than the grant, and each renewal checks the grant again. Revoked access ends within the lifetime of one credential, which is at most 15 minutes. GitHub and services that swap an [OpenID Connect](/access-proxy/oidc) token decide on their own lifetime, often an hour, so a role for them needs a `maxDuration` at least that long. If somebody changes what the role opens or who has to approve it, the grant can no longer be renewed: ask for it again.

## Why delivery matters

With a local proxy, the engineer's client sends its requests through the laptop agent, and rules decide on each one. With an installed credential, the client contacts the cluster directly. A rule limiting the grant to 30 minutes still applies, but no proxy sees the calls.

If you need every request checked, offer only proxy modes. If a separate workflow needs the credential itself, give it its own role and review the [rules that cannot reach it](/access-proxy/modes).

:::warning
A proxy hides the credential, not what it can do. Any program running as the user can use the access they hold. Keep roles narrow and grants short.
:::

## When something fails

Nothing falls back to a weaker mode.

| What happens | Result |
| --- | --- |
| The broker is down | No new grants. Live credentials end within their lifetime, and Google Cloud roles expire by themselves |
| A gateway or the laptop agent is down | Requests fail |
| A grant cannot be recorded | It is refused |
| A laptop is lost | An administrator [revokes the device](/access-proxy/setup#end-what-somebody-else-has). Its tokens and renewals stop at once, and credentials that it has within 15 minutes |
| Somebody leaves | Once their Google account is suspended, they cannot sign in again. An administrator [revokes the person](/access-proxy/setup#end-what-somebody-else-has) to end what they have now |

[Use your first role](/access-proxy/setup) or compare [approval and delivery modes](/access-proxy/modes).
