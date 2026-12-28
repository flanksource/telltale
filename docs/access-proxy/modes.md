---
description: Choose who approves a grant, and where its credential goes.
---

# Approval and delivery modes

Approval controls who must agree to a grant. Delivery controls where the credential goes. The example below uses five roles so you can compare both choices in one review.

Today, a role works with the approval `auto` or `self`, and with `install` or `remote-proxy`:

| Delivery | Works today for |
| --- | --- |
| `install` | GitHub Apps, AWS, Google Cloud service accounts, Kubernetes and OpenID Connect |
| `remote-proxy` | Anthropic, OpenAI, Cloudflare, MCP and HTTP, through the [access gateway](/access-proxy/gateway) |
| `local-proxy`, `install-auto`, a person's own account | Nothing yet |

A policy can already name the others, and `telltale access request` warns if a grant opens nothing. See [what works today](/access-proxy/concepts#what-works-today).

## Delivery

| Example role | Delivery | Who handles the credential | Can the proxy see every request? |
| --- | --- | --- | --- |
| `gateway` | `remote-proxy` | The gateway adds it upstream | Yes |
| `laptop` | `local-proxy` | The laptop agent keeps it in memory | Yes |
| `one-command` | `install` | A single command receives it | No |
| `tool-helper` | `install-auto` | The tool's helper keeps it during the grant | No |
| `team-member` | Omit `access` | The person's own account gains membership | No |

A role can offer several methods. Put the default first. Without `--access`, `telltale access request` takes the first one that gives you something to use today. Even one install option means the role can bypass proxy inspection. Compare the [AWS example](/access-proxy/aws) for a proxy-only role and a separate role that offers both install methods.

## Approval

| Mode | Example | Requirements |
| --- | --- | --- |
| `auto` | Gateway reads | No manual approval. The only choice for [workloads](/access-proxy/openai). |
| `self` | Namespace logs | The requester supplies a reason. |
| `self-2fa` | Inventory command | The requester supplies a reason and confirms with a passkey. |
| `two-man` | Reporting helper | A different person matching `approvers` must agree, on their phone or in a browser. Both people confirm with a passkey. |

For emergency access, see [GitHub emergency ownership](/access-proxy/github). It combines `self-2fa`, `emergency: true` and a list of people to notify. In the design, the grant starts without waiting for another person, lasts one hour or less, and is reviewed by somebody else afterwards. None of this is available yet. Today, the broker refuses every request for an emergency role, since it can't tell the approvers.

## Work through a support incident

An engineer signed in through Google with the group `support@example.com` is investigating a failed checkout. Each step below uses a different delivery method. None of the five can be used yet, since each needs a proxy, a passkey or both. For steps that you can try now, see [Kubernetes](/access-proxy/kubernetes) and [AWS](/access-proxy/aws). The policy is `examples/access-proxy/modes.yaml` in the repository.

```yaml file="../../examples/access-proxy/modes.yaml"
```

### Read the checkout source

The role is automatic, so it needs no reason. The gateway adds a GitHub App token that can only read `storefront`.

```sh
telltale access request gateway --duration 10m
git clone https://github.com/example/storefront
```

### Check the failing order

The local proxy handles log reads in `orders`, and refuses any delete.

```sh
telltale access request laptop --duration 20m --reason "Trace order 1042"
kubectl logs deployment/checkout -n orders
```

### List the staging instances once

One command receives AWS credentials, after the engineer confirms with a passkey.

```sh
telltale access request one-command --duration 10m --reason "Compare instances for order 1042"
telltale access exec one-command -- aws ec2 describe-instances
```

### Compare several reports

Somebody else in `reports@example.com` has to approve. The helper then uses the reporting account until the grant ends.

```sh
telltale access request tool-helper --duration 45m --reason "Compare checkout reports for order 1042"
```

### Join the response team

The engineer's own GitHub account joins `example/support`, and leaves it when the grant ends.

```sh
telltale access request team-member --duration 30m --reason "Join the response for order 1042"
```

## Find what a rule cannot reach

```sh
telltale access policies explain examples/access-proxy/modes.yaml --json
```

Inspect `unenforced` in the output. It is empty for `gateway` and `laptop`. The other three rows name `no-delete` because those requests go directly to the upstream. The `unenforced: true` in the YAML records this gap. It provides no protection against deletes.

### Require inspection for the inventory step

Copy the policy to `modes.yaml`, remove only the `unenforced: true` line in `one-command` and run `telltale access policies validate modes.yaml`. The CLI reports the missing acknowledgment.

```text
Error: access policy delivery: role "one-command": spec.policy @id "no-delete" cannot reach its requests, since access install gives the credential away: use only proxies, or accept it with unenforced: true
```

If the tool can use a gateway, change that role to `access: [remote-proxy]` and leave the acknowledgment out. Run both commands again. The `one-command` row should now have an empty `unenforced` field. The reporting helper and team membership still bypass the proxy. If the inventory tool requires a credential directly, the proxy cannot meet this inspection requirement.
