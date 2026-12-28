---
description: Give access to any HTTP API through a gateway that keeps the credential.
---

# HTTP access

## Review a disputed invoice without allowing edits

A Google user in `engineering@example.com` needs 20 minutes to inspect invoice 1042. Use "Investigate invoice 1042" as the reason. The gateway adds the credential named `billing` to each call to `https://billing.example.com`.

### Prepare the policy

Save the following as `http.yaml` in a new working directory. In a repository checkout, you can also copy `examples/access-proxy/http.yaml`. You can [check it](/access-policies#write-a-policy) without a sign-in or a credential.

```yaml file="../../examples/access-proxy/http.yaml"
```

### Check the result

```sh
telltale access policies validate http.yaml --yaml
telltale access policies explain http.yaml --json
```

Validation prints the policy. Compare these fields from the role summary.

| Role | Target | Callers | Approval | Access | Longest |
| --- | --- | --- | --- | --- | --- |
| `invoice-reader` | `http` | `people` | `self` | `remote-proxy` | `45m` |

### Use the role

```sh
telltale access request invoice-reader --duration 20m --reason "Investigate invoice 1042"
telltale access exec invoice-reader --variable BILLING -- sh -c 'curl -H "Authorization: Bearer $BILLING_TOKEN" "$BILLING_URL/v2/invoices/1042"'
```

Telltale does not know which variables your program reads, so you give it a name. `BILLING` makes `BILLING_URL` and `BILLING_TOKEN`.

The request fits the 45-minute cap. Both the method and the path decide what passes.

| Example request | Result |
| --- | --- |
| `GET /v2/invoices/1042` | Allowed by the first path. |
| `HEAD /v2/invoices/1042` | Allowed by the same path. |
| `GET /v2/invoices/1042/items/3/tax` | Allowed by the second path. |
| `PATCH /v2/invoices/1042` | Refused. The role does not have this method. |
| `GET /v2/customers/1042` | Refused. Neither path covers customers. |
| `GET /v2/invoices/%2e%2e/customers` | Refused. A server could read the path as another one. |

The three CEL expressions return their inputs unchanged. Any `transform` needs the [transform Worker](/access-proxy/broker-cloudflare#run-transforms), so leave out what you don't use. To leave a field out of what the caller gets, change `response`.

### Reproduce a validation failure

Lowercase the first method in the list. Replace `methods: [GET, HEAD]` with `methods: [get, HEAD]` in your copy.

```sh
telltale access policies validate http.yaml
```

```text
Error: access policy http-access: role "invoice-reader": http: methods: "get" is not one of GET, HEAD, OPTIONS, POST, PUT, PATCH, DELETE
```

Restore `GET` in uppercase. Keep `PATCH` out of the list to preserve read-only access. Rerun validation to confirm the correction.

## HTTP fields

| Field | Meaning |
| --- | --- |
| `http.url` | Base address following the [public URL rules](/access-proxy/reference#public-urls). |
| `http.credential` | Name of the credential in the [access gateway](/access-proxy/gateway): a key of `CREDENTIALS` on Cloudflare, or a [Connection](/access-proxy/gateway-kubernetes#3-add-the-connections) on Kubernetes. |
| `http.methods` | One or more of `GET`, `HEAD`, `OPTIONS`, `POST`, `PUT`, `PATCH` and `DELETE`. |
| `http.paths` | Nonempty list of patterns starting with `/`. Use `*` within a path segment and `**` for multiple segments. |

All four fields are required. Only `remote-proxy` is accepted. The example passes the grant, request and response through unchanged so you can edit one [CEL expression](/access-proxy/rules) at a time. To give a program access with no broker, see [Give access without credentials](/proxies/credentials).
