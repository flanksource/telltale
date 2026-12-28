---
description: Give access to the OpenAI API through a gateway that keeps the key.
---

# OpenAI access

## Index the documentation from the main branch

A CI job rebuilds a documentation search index in 12 minutes. It should use the embedding model `text-embedding-3-small` through the gateway. Restrict the policy to the `example/docs` main branch and give it a 20-minute ceiling.

### Prepare the policy

Save the following as `openai.yaml` in a new working directory. In a repository checkout, you can also copy `examples/access-proxy/openai.yaml`. You can [check it](/access-policies#write-a-policy) without a sign-in or a credential.

```yaml file="../../examples/access-proxy/openai.yaml"
```

### Check the result

```sh
telltale access policies validate openai.yaml --yaml
telltale access policies explain openai.yaml --json
```

Validation prints the policy. Compare these fields from the role summary.

| Role | Target | Callers | Approval | Access | Longest |
| --- | --- | --- | --- | --- | --- |
| `index-docs` | `openai` | `workloads` | `auto` | `remote-proxy` | `20m` |

### Use the role

The job [exchanges the token](/access-proxy/jobs) that GitHub signs for it for one from the broker, and sends its requests to the gateway. There is no key in the repository's secrets.

1. **Match the job.** The provider is `github-actions` and the subject is `repo:example/docs:ref:refs/heads/main`. A job on the `preview` branch has another subject, so it is refused. A person signed in through a client also falls outside this workload policy.
2. **Review the model.** The job can use `text-embedding-3-small`. The gateway refuses `text-embedding-3-large`. Changing it to `"text-embedding-*"` would broaden the scope.
3. **Check delivery.** The gateway adds the API key stored as `indexing-key`. A 12-minute job fits the limit. A job that runs for 25 minutes loses access after 20.

The summary confirms `workloads`, `auto` and `20m`. Inspect the validated YAML for the exact subject and model.

### Reproduce a validation failure

Change the approval mode while leaving `callers: workloads` in place. Replace `approval: auto` with `approval: self` in your copy.

```sh
telltale access policies validate openai.yaml
```

```text
Error: access policy openai-access: role "index-docs": approval self needs a person: a workload can only have auto; use GitHub's environment approvals to involve somebody
```

Restore `auto`. If a person must authorize the job, configure that approval in the workflow environment. Rerun validation to confirm the correction.

## OpenAI fields

- `openai.credential` names the API key in the [access gateway](/access-proxy/gateway): a key of `CREDENTIALS` on Cloudflare, or a [Connection](/access-proxy/gateway-kubernetes#3-add-the-connections) on Kubernetes.
- `openai.models` requires at least one model ID or glob. Use an exact name for a single model, `"text-embedding-*"` for a family or `"*"` for all matching names.

Both fields are required. Only `remote-proxy` is accepted. The gateway finds the model in the body of a request, so requests that name none are refused, such as lists of models and file uploads.

## Run Codex with a role

For people, `telltale access exec` gives OpenAI's SDKs their address and key in `OPENAI_BASE_URL` and `OPENAI_API_KEY`. Codex reads its address only from its settings, so pass it on. The role `coding` stands for one of your own that lists the model:

```sh
telltale access exec coding -- sh -c 'codex exec -c openai_base_url="\"$OPENAI_BASE_URL\"" "Explain this repository"'
```

Codex first tries a WebSocket, which the gateway refuses, and then uses HTTPS.

The CLI checks the pattern without contacting OpenAI. To inspect the traffic of a running client, see [Record AI calls](/proxies/ai).
