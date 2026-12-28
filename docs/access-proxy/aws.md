---
description: Give time-limited access to AWS through an IAM role that trusts the broker.
---

# AWS access

## Inventory staging instances for an incident

A Google user in `engineering@example.com` needs a 20-minute inventory of staging instances in `eu-west-1`. The reason is "OPS-417 compare running instances with the deployment list". Choose between a proxied session and a tool that needs its own AWS credentials.

### Prepare the policy

Save the following as `aws.yaml` in a new working directory. In a repository checkout, you can also copy `examples/access-proxy/aws.yaml`. You can [check it](/access-policies#write-a-policy) without a sign-in or a credential.

```yaml file="../../examples/access-proxy/aws.yaml"
```

### Check the result

```sh
telltale access policies validate aws.yaml --yaml
telltale access policies explain aws.yaml --json
```

Validation prints the policy. Compare these fields from the role summary.

| Role | Target | Callers | Approval | Access | Longest |
| --- | --- | --- | --- | --- | --- |
| `inventory-proxy` | `aws` | `people` | `self-2fa` | `local-proxy, remote-proxy` | `30m` |
| `inventory-cli` | `aws` | `people` | `self` | `install, install-auto` | `30m` |

### Use the role

```sh
telltale access request inventory-cli --duration 20m --reason "OPS-417 compare running instances with the deployment list"
telltale access exec inventory-cli -- aws ec2 describe-instances
```

1. **Run a single inventory command.** The request starts at once, and only the command after `--` gets the credential. For several commands that use a credential helper, add `--access install-auto` to the request, which is [not available yet](/access-proxy/concepts#what-works-today). Both options put requests outside the proxy.
2. **Inspect through a proxy.** Not available yet: `inventory-proxy` needs a second factor and a proxy. Once both are there, ask for `inventory-proxy` and run `aws ec2 describe-instances --region eu-west-1` as it is. The AWS CLI signs with placeholder keys. The local proxy checks the request, then signs it again with the credentials of `staging-inventory`. The gateway is an alternative. The session policy allows only `ec2:DescribeInstances`, so AWS itself refuses `ec2:TerminateInstances`.
3. **Compare limits.** Only the first role requires a second factor. Both allow 20 minutes. A 35-minute request exceeds both limits. Only the first role has a session policy. To keep the second equally narrow, copy the same `sessionPolicy` block into its `aws` section and revalidate.

The role summary omits the session policy. Inspect that JSON in the validated document before concluding that both roles have the same permissions.

### Reproduce a validation failure

In the first `sessionPolicy` block, remove the value of `Resource` while leaving the colon. Replace `"Resource":"*"` with `"Resource":` in your copy.

```sh
telltale access policies validate aws.yaml
```

```text
Error: access policy aws-access: role "inventory-proxy": aws: sessionPolicy is not JSON
```

Restore the quoted `"*"` value. The validator can parse the JSON again. Check the allowed action separately. Rerun validation to confirm the correction.

The proxy refuses presigned URLs, streaming uploads and requests signed with SigV4a. Use an install mode for tools that need them.

## Trust the broker

Add the broker to the account as an OpenID Connect identity provider. In the trust policy of each role, allow `sts:AssumeRoleWithWebIdentity` and pin both claims of its token:

- `aud`, which is `sts.amazonaws.com`. Give the provider the same audience.
- `sub`, which is `role:<role name>:<email>`, such as `role:inventory-proxy:ada@example.com`. For a job it is `workload:<role name>:<issuer>/<subject>`, with the name that `issuer` has in your policies.

Without a condition on `sub`, any role in any policy could assume it. No AWS key is stored anywhere.

The broker assumes the role itself, so that nobody can leave out the session policy. It adds a statement that denies everything once the credential is over, because AWS has no session shorter than 15 minutes and a grant can have less left. CloudTrail names the session after the person's email.

## AWS fields

| Field | Meaning |
| --- | --- |
| `aws.role` | Required IAM role ARN with a 12-digit account ID and a role path or name. |
| `aws.region` | Required region name, such as `eu-west-1`. |
| `aws.sessionPolicy` | Optional JSON string that narrows the session. Each statement needs an `Effect`, an `Action` and a `Resource`, or the `Not` form of the last two. Use a YAML block scalar to keep JSON intact. |

A policy accepts all four [delivery modes](/access-proxy/modes). Only `install` works today. The CLI checks the form of the ARN, the region and the statements of the session policy locally. It does not assume the role or confirm the trust relationship. For recording calls from a command, see [Record AWS calls](/proxies/aws).
