---
description: Give access to any service that trusts OpenID Connect tokens.
---

# OpenID Connect access

Use `oidc` for a service that has no guide of its own but trusts OpenID Connect tokens, or swaps them for its own. The broker signs a token for one audience. Nobody stores a secret.

## Read Azure resources, and call an API of your own

An engineer in the Google group `engineering@example.com` is comparing the resources of a subscription with what an internal orders API reports. Azure swaps the broker's token for one of its own. The orders API checks the broker's token itself.

### Prepare the policy

Save the following as `oidc.yaml` in a new working directory. In a repository checkout, you can also copy `examples/access-proxy/oidc.yaml`. You can [check it](/access-policies#write-a-policy) without a sign-in or a credential.

```yaml file="../../examples/access-proxy/oidc.yaml"
```

### Check the result

```sh
telltale access policies validate oidc.yaml --yaml
telltale access policies explain oidc.yaml --json
```

Validation prints the policy. Compare these fields from the role summary.

| Role | Target | Callers | Approval | Access | Longest |
| --- | --- | --- | --- | --- | --- |
| `azure-reader` | `oidc` | `people` | `self` | `install` | `2h` |
| `orders-api` | `oidc` | `people` | `self` | `install` | `1h` |

### Use the roles

```sh
telltale access request azure-reader orders-api --duration 45m --reason "Compare resources for order 1042"
telltale access exec azure-reader orders-api --variable azure-reader=AZURE_TOKEN --variable orders-api=ORDERS_TOKEN -- ./compare.sh
```

Telltale does not know which variable your program reads, so you name one for each role. With a single role, `--variable ORDERS_TOKEN` is enough.

```sh
curl -H "Authorization: Bearer $AZURE_TOKEN" "https://management.azure.com/subscriptions?api-version=2022-12-01"
curl -H "Authorization: Bearer $ORDERS_TOKEN" https://orders.example.com/v1/orders/1042
```

1. **Azure.** The broker signs a token for `api://AzureADTokenExchange` and sends it to Microsoft Entra, which answers with a token for Azure's API. The command gets only the second one. Entra decides how long it lasts, usually about an hour.
2. **The orders API.** Without `exchange`, the command gets the token that the broker signed. It lasts up to 15 minutes.

### Reproduce a validation failure

Aim the second role at AWS. Replace `audience: https://orders.example.com` with `audience: sts.amazonaws.com` in your copy.

```sh
telltale access policies validate oidc.yaml
```

```text
Error: access policy oidc-access: role "orders-api": oidc: audience "sts.amazonaws.com" is that of another type of target: use aws or kubernetes, which limit what the token opens
```

Restore the address of the API. Rerun validation to confirm the correction.

## Trust the broker

The service reads the broker's keys from `/.well-known/openid-configuration` at the broker's address. It has to check three claims:

- `iss`, the broker's address.
- `aud`, the role's `audience`.
- `sub`, which is `role:<role name>:<email>`, such as `role:orders-api:ada@example.com`. For a job it is `workload:<role name>:<issuer>/<subject>`, with the name that `issuer` has in your policies.

A service that ignores `sub` accepts the token of any role with the same audience.

For Azure, add a federated credential to the application in `clientId`, with the broker's address as the issuer. Entra compares the subject exactly, so it needs one federated credential for each person or job. The application's own role assignments decide what it can read.

## OpenID Connect fields

| Field | Meaning |
| --- | --- |
| `oidc.audience` | Required. Whom the signed token is for. The audiences of AWS, Kubernetes and the access gateway are refused. |
| `oidc.exchange.url` | Token endpoint that swaps the signed token, following the [public URL rules](/access-proxy/reference#public-urls). Leave out `exchange` to use the signed token itself. |
| `oidc.exchange.grant` | `client-credentials` for Microsoft Entra ([RFC 7523](https://datatracker.ietf.org/doc/html/rfc7523)), or `token-exchange` ([RFC 8693](https://datatracker.ietf.org/doc/html/rfc8693)). |
| `oidc.exchange.clientId` | Required for `client-credentials`. |
| `oidc.exchange.scopes` | Optional scopes to ask for. |
| `oidc.exchange.audience` | For `token-exchange` only. Whom the token to use is for. |

Only `install` is accepted, because Telltale cannot tell where the token goes. A token from an exchange can outlast the grant, but never the role's `maxDuration`: the broker refuses one that lasts longer. Set `maxDuration` to at least the lifetime that the endpoint gives.
