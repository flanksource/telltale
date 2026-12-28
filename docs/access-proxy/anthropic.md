---
description: Give access to the Anthropic API through a gateway that keeps the key.
---

# Anthropic access

## Allow a writing assistant to compare model versions

A technical writer in the Google group `engineering@example.com` wants 45 minutes to compare release-note drafts. Use the reason "Compare release notes for the staging release". Keep the upstream API key behind the gateway and allow the Sonnet family.

### Prepare the policy

Save the following as `anthropic.yaml` in a new working directory. In a repository checkout, you can also copy `examples/access-proxy/anthropic.yaml`. You can [check it](/access-policies#write-a-policy) without a sign-in or a credential.

```yaml file="../../examples/access-proxy/anthropic.yaml"
```

### Check the result

```sh
telltale access policies validate anthropic.yaml --yaml
telltale access policies explain anthropic.yaml --json
```

Validation prints the policy. Compare these fields from the role summary.

| Role | Target | Callers | Approval | Access | Longest |
| --- | --- | --- | --- | --- | --- |
| `writing-assistant` | `anthropic` | `people` | `self` | `remote-proxy` | `1h` |

### Use the role

```sh
telltale access request writing-assistant --duration 45m --reason "Compare release notes for the staging release"
telltale access exec writing-assistant -- claude --model claude-sonnet-example
```

Claude Code and Anthropic's SDKs get their address and key from `ANTHROPIC_BASE_URL` and `ANTHROPIC_AUTH_TOKEN`. Some versions of Claude Code use a Haiku model for small tasks in the background. Those requests are refused unless the role lists it too.

1. **Choose the key.** The writer's client sends its requests to the gateway, which adds the API key stored as `writing-key`. The policy contains only that name, and the key never reaches the laptop.
2. **Choose a model.** The gateway refuses a model that the role does not list. The pattern `claude-sonnet-*` matches the illustrative ID `claude-sonnet-example`. It excludes `claude-haiku-example` and the bare name `claude-sonnet`, which lacks the trailing hyphen. These examples illustrate string matching, independent of model availability.
3. **Pin one version.** To restrict the comparison to a single approved version, replace the glob with the exact ID from your account. Validate again. The role summary remains the same because model IDs only appear in the policy document.

The 45-minute request fits the one-hour limit. A 90-minute request is refused.

### Reproduce a validation failure

Replace the wildcard with an unclosed character class. Replace `models: ["claude-sonnet-*"]` with `models: ["claude-sonnet-["]` in your copy.

```sh
telltale access policies validate anthropic.yaml
```

```text
Error: access policy anthropic-access: role "writing-assistant": anthropic: models: "claude-sonnet-[" is not the name of a model or a glob
```

Restore `claude-sonnet-*` or supply a single exact model ID. Keep the pattern quoted in YAML. Rerun validation to confirm the correction.

## Anthropic fields

- `anthropic.credential` names the API key in the [access gateway](/access-proxy/gateway): a key of `CREDENTIALS` on Cloudflare, or a [Connection](/access-proxy/gateway-kubernetes#3-add-the-connections) on Kubernetes. Keep the key value out of the policy.
- `anthropic.models` lists one or more model IDs or glob patterns. The example selects names starting with `claude-sonnet-`. Replace the pattern with one exact ID to pin a version.

Both fields are required. Only `remote-proxy` is accepted. The gateway finds the model in the body of a request, so requests that name none are refused, such as lists of models and message batches. So is a request of more than 16 MiB. Validation checks glob syntax locally and does not query the provider's model catalog. For tracing an existing client, see [Record AI calls](/proxies/ai).
