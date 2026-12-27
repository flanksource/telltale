# Access Proxy

Access Proxy gives people, AI agents and CI jobs access for a limited time. They ask for a role, somebody approves it if the role needs that, and Telltale adds the credential to each request on its way out. When the time is up, access ends.

```sh
telltale access login
telltale access request inspect-orders --access install --duration 20m --reason "Trace order 1042"
telltale access exec inspect-orders -- kubectl logs deployment/checkout -n orders
```

Every upstream below can be used today, for roles that need nobody else and no second factor. The guides describe the whole design, and [what works today](/access-proxy/concepts#what-works-today) says which parts are not available yet.

An `AccessPolicy` says who can ask for a role, who has to approve it and how the access reaches their tools. Start with [setup](/access-proxy/setup) to use a role, or [concepts](/access-proxy/concepts) to see how the parts fit together.

## Choose an upstream

Each guide has a complete policy, the commands that use it and a mistake to try, with the error it gives.

| Upstream | Example | Available delivery |
| --- | --- | --- |
| [GitHub](/access-proxy/github) | Review pull requests, join a team or request emergency ownership | App via all four modes, or personal account |
| [AWS](/access-proxy/aws) | Read inventory with an IAM role | All four modes |
| [Google Cloud](/access-proxy/gcp) | Query reports or request IAM roles | Service account via all four modes, or personal account |
| [Kubernetes](/access-proxy/kubernetes) | Read logs in selected namespaces or administer a cluster | Local proxy or either install mode |
| [Anthropic](/access-proxy/anthropic) | Select a model family | Remote proxy |
| [OpenAI](/access-proxy/openai) | Let a workload use one embedding model | Remote proxy |
| [Cloudflare](/access-proxy/cloudflare) | Scope migration access to one account | Remote proxy |
| [MCP](/access-proxy/mcp) | Offer a search tool | Remote proxy |
| [HTTP](/access-proxy/http) | Read invoices over HTTPS | Remote proxy |
| [OpenID Connect](/access-proxy/oidc) | Read Azure resources, or call an API of your own | `install` |

## Reference

- [Approval and delivery modes](/access-proxy/modes) compares who has to agree and where the credential goes.
- [AccessPolicy and CLI](/access-proxy/reference) covers the commands, document fields, principal selectors and role constraints.
- [Cedar and CEL](/access-proxy/rules) lists grant actions, context fields, transform inputs and how to identify rules that cannot reach a request.
- [Review an access policy](/access-policies) checks a policy before it is merged.
