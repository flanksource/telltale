---
description: Give access to the Cloudflare API through a gateway that keeps the token.
---

# Cloudflare access

## Restrict a database migration to the release job

A GitHub Actions job migrates the storefront database after a merge to main. It uses the gateway in place of Cloudflare's API, so the repository stores no API token.

### Prepare the policy

Save the following as `cloudflare.yaml` in a new working directory. In a repository checkout, you can also copy `examples/access-proxy/cloudflare.yaml`. You can [check it](/access-policies#write-a-policy) without a sign-in or a credential.

```yaml file="../../examples/access-proxy/cloudflare.yaml"
```

### Check the result

```sh
telltale access policies validate cloudflare.yaml --yaml
telltale access policies explain cloudflare.yaml --json
```

Validation prints the policy. Compare these fields from the role summary.

| Role | Target | Callers | Approval | Access | Longest |
| --- | --- | --- | --- | --- | --- |
| `migrate-database` | `cloudflare` | `workloads` | `auto` | `remote-proxy` | (empty) |

### Use the role

The job [exchanges the token](/access-proxy/jobs) that GitHub signs for it for one from the broker. It then runs Wrangler with `CLOUDFLARE_API_BASE_URL` set to the address that it got and `/client/v4`, and with the token in `CLOUDFLARE_API_TOKEN`. For a person, `telltale access exec` sets both.

1. **Identify the job.** The policy matches `github-actions` and `repo:example/storefront:ref:refs/heads/main`. A job on a feature branch has a different subject and is refused. So is a job in `example/docs`.
2. **Check the destination.** The gateway adds the API token stored as `migrations`, for this account alone. The role has only `d1:write`, so the job cannot deploy a Worker. It can write to every database in the account.
3. **Set a shorter window.** The initial summary has a blank **Longest** column. The automatic grant ceiling is 12 hours. For a ten-minute migration, add `maxDuration: 15m` alongside `approval` and rerun both commands. **Longest** should now read `15m`.

### Reproduce a validation failure

Change the permission to a service name with no operation. Replace `permissions: ["d1:write"]` with `permissions: ["d1"]` in your copy.

```sh
telltale access policies validate cloudflare.yaml
```

```text
Error: access policy cloudflare-access: role "migrate-database": cloudflare: permissions: "d1" is not a permission, such as d1:write
```

Restore `d1:write` and retain the account ID as a quoted string. Rerun validation to confirm the correction.

## Cloudflare fields

| Field | Meaning |
| --- | --- |
| `cloudflare.credential` | Name of the API token in the [access gateway](/access-proxy/gateway): a key of `CREDENTIALS` on Cloudflare, or a [Connection](/access-proxy/gateway-kubernetes#3-add-the-connections) on Kubernetes. |
| `cloudflare.account` | Account ID of exactly 32 lowercase hexadecimal characters. Quote it to preserve leading zeros. |
| `cloudflare.permissions` | Nonempty list of colon-separated permissions. Each segment uses lowercase letters, digits or hyphens. |

All three fields are required. Only `remote-proxy` is accepted. The validator checks permission syntax without looking up the token's permissions. To deploy from GitHub Actions with finer rules and no broker, see the [Cloudflare gateway](/cloudflare-gateway).
