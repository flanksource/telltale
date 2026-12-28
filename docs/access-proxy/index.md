---
description: Give people, AI agents, and CI jobs access for a limited time, without handing over credentials.
---

# Access Proxy

Access Proxy gives people, AI agents and CI jobs access for a limited time. They ask for a role, an access broker checks its policies and records the grant, and their tool gets a credential that ends by itself. Secrets that can't end by themselves, such as an API key, stay in a gateway.

```sh
telltale access login
telltale access request inspect-orders --access install --duration 20m --reason "Trace order 1042"
telltale access exec inspect-orders -- kubectl logs deployment/checkout -n orders
```

You can use every upstream below today, for roles that need nobody else and no second factor. The guides also describe parts of the design that aren't available yet, and say so. [What works today](/access-proxy/concepts#what-works-today) has the whole list.

An `AccessPolicy` says who can ask for a role, who has to approve it and how the access reaches their tools. [Concepts](/access-proxy/concepts) shows how the parts fit together.

## Start here

| You want to | Go to |
| --- | --- |
| Use a role that somebody offers you | [Set up your computer](/access-proxy/setup) |
| Try all of it, from nothing to a working grant | [Give access with your first broker](/tutorials/first-broker) |
| Run a broker for your team | [Run a broker](/access-proxy/broker) |
| Offer services that need an API key | [Run the access gateway](/access-proxy/gateway) |
| Write or review a policy | [Review a policy](/access-policies) |

## Choose an upstream

Each guide has a complete policy, the commands that use it and a mistake to try, with the error it gives.

| Upstream | Example | Delivery that works today |
| --- | --- | --- |
| [GitHub](/access-proxy/github) | Review pull requests, join a team or request emergency ownership | `install`, for tokens of an App |
| [AWS](/access-proxy/aws) | Read inventory with an IAM role | `install` |
| [Google Cloud](/access-proxy/gcp) | Query reports or request IAM roles | `install`, for service accounts |
| [Kubernetes](/access-proxy/kubernetes) | Read logs in selected namespaces or administer a cluster | `install` |
| [Anthropic](/access-proxy/anthropic) | Select a model family | `remote-proxy` |
| [OpenAI](/access-proxy/openai) | Let a workload use one embedding model | `remote-proxy` |
| [Cloudflare](/access-proxy/cloudflare) | Scope migration access to one account | `remote-proxy` |
| [MCP](/access-proxy/mcp) | Offer a search tool | `remote-proxy` |
| [HTTP](/access-proxy/http) | Read invoices over HTTPS | `remote-proxy` |
| [OpenID Connect](/access-proxy/oidc) | Read Azure resources, or call an API of your own | `install` |

## Reference

- [Approval and delivery modes](/access-proxy/modes) compares who has to agree and where the credential goes.
- [AccessPolicy and CLI](/access-proxy/reference) covers the commands, document fields, principal selectors and role constraints.
- [Cedar and CEL](/access-proxy/rules) lists grant actions, context fields, transform inputs and how to identify rules that cannot reach a request.
- [Review an access policy](/access-policies) checks a policy before it is merged.
