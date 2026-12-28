---
description: Write Cedar rules and CEL transforms for access policies.
---

# Cedar and CEL reference

Use Cedar to decide whether an action is allowed. Use CEL to describe a change to a grant, tool list, request or response. Put rules under `spec` for all roles or on an individual role for that target. The broker applies them to grants, and the [access gateway](/access-proxy/gateway) to each request. `telltale access policies validate` checks them before you merge.

## Grant actions

| Cedar action | Decision |
| --- | --- |
| `access:request` | May the caller ask for this role? |
| `access:approve` | May this person approve the requester's grant? |
| `access:redeem` | May the caller use the grant? |
| `access:renew` | May the caller keep using the grant, for the next credential? It never lasts longer than was agreed. |

Before Cedar runs, Telltale checks the role offer, positive duration, delivery method and required reason. For approval, the approver must be a person matching the role's approvers. Matching provider and subject, or the same nonempty email ignoring case, prevents self-approval. A policy administrator cannot use ordinary self-approval with a second factor for a privileged role. The emergency path is an exception.

Policy and role rules are evaluated separately. Both must allow the grant. Where a level has no grant permit, the role supplies the starting permissions and forbids narrow them. Once a level includes a grant permit, each grant action needs a matching permit at that level. A role permit cannot override a policy denial.

## Grant inputs

| Expression | Value |
| --- | --- |
| `principal` | `User` for a signed-in client, otherwise `Workload`. On approval this is the approver. |
| `principal.issuer`, `principal.subject` | Provider and subject. String claims are also available as entity tags. |
| `principal.groups` | Set of group names when supplied as a list. |
| `principal.email`, `principal.email_verified` | Available on a user with an email claim. |
| `resource` | `Role` entity identified by the role name. |
| `resource.target`, `resource.approval` | Upstream identifier and approval mode. |
| `resource.privileged`, `resource.emergency` | Boolean role flags. |
| `context.reason`, `context.minutes` | Trimmed reason and duration in whole minutes, after `transform.grant`. |
| `context.access`, `context.client` | Delivery method and acting caller's client identifier. |
| `context.requester` | Original requester when supplied for approval. |

Every rule needs a unique `@id` within its Cedar document. The [Kubernetes example](/access-proxy/kubernetes) uses this rule to require an incident reference on privileged requests.

```yaml
policy: |
  @id("incident-ticket")
  forbid (principal, action == Action::"access:request", resource)
  when { resource.privileged && !(context.reason like "*OPS-*") };
```

## Proxy request actions

Use `action in Action::"read"`, `"write"`, `"delete"` or `"call"` for categories across targets. For one operation, use a qualified name such as `action == Action::"github:pulls/merge"`. Role rules may only name their own target prefix. The recognized prefixes are `github`, `aws`, `gcp`, `k8s`, `anthropic`, `openai`, `cloudflare`, `mcp`, `http` and `oidc`. A recognized prefix and nonempty suffix pass the target-name check. Verify the operation name against the upstream independently.

Through the gateway, the policy's and the role's rules each have to allow a request, as they do a grant. Without a permit on requests, a level allows what the role covers, and its forbids narrow that. Once a level has one, each request needs a matching permit there. No permit reaches past what the role lists, such as its models, paths or tools.

| Upstream | Actions | Resource |
| --- | --- | --- |
| Anthropic and OpenAI | `anthropic:call` or `openai:call` for each POST, and `:read`, `:write` and `:delete` | `Model::"<model>"`, or `AI::"anthropic"` and `AI::"openai"` for requests that name none |
| HTTP | `http:<method>`, such as `http:GET` | `Path::"/v2/invoices/1042"` |
| MCP | `mcp:<tool>`, and `mcp:connect` for the connection | `Server::"<role>"` |
| Cloudflare | `cloudflare:<service>:<read or write>`, such as `cloudflare:d1:write` | As for the [Cloudflare gateway](/cloudflare-gateway) |

A rule with no action restriction covers both grants and requests. For roles that can bypass a proxy, validation rejects role-specific request rules and request transforms. For shared ones, review the [delivery comparison](/access-proxy/modes) before acknowledging the gap with `unenforced: true`. Grant-only restrictions remain in effect.

## CEL transform inputs

Each expression returns the replacement value. One that fails lets nothing through. Choose at least one field under `transform`. Every expression can read `caller` and `role` in addition to the inputs below.

| Field | Scope | Additional variables | Pass-through expression |
| --- | --- | --- | --- |
| `grant` | All | `grant` | `grant` |
| `tools` | MCP tool list | `tools`, `server` | `tools` |
| `request` | Policy level or non-MCP role | `request`, `endpoint` | `request` |
| `response` | Policy level or non-MCP role | `response`, `request`, `endpoint` | `response` |
| `request` | MCP role | `method`, `params`, `server` | `params` |
| `response` | MCP role | `result`, `method`, `params`, `server` | `result` |

`grant` has `minutes`, `access` and `reason`. The expression runs before Cedar and before anybody is asked to approve, first the policy's and then the role's. It can lower `minutes` and change `access` to a proxy mode of the role. Anything else is refused, such as more time or another reason. This caps every grant at an hour:

```yaml
transform:
  grant: 'grant.minutes > 60 ? grant.merge({"minutes": 60}) : grant'
```

The policy-level `tools` field requires at least one MCP role. Put expressions using `params` or `result` directly on the MCP role. For complete files, compare [filtering MCP tools](/access-proxy/mcp) with [HTTP request and response transforms](/access-proxy/http).
