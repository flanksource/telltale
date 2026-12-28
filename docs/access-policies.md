---
description: Write, check, and review the AccessPolicy that says who can ask for which role.
---

# Review access policies

An `AccessPolicy` describes which roles people or workloads can request, who must approve them, and how long access can last. Check each change with the CLI before you merge it. These commands read local files. They need no sign-in, and they change no access.

## Write a policy

The file is an ordinary Kubernetes resource, also for a broker that runs on Cloudflare.

1. Choose [an upstream](/access-proxy/) and copy its example into a new YAML file.
2. Change `metadata.name` and match your identity provider with `spec.principals`. For a job, set `callers: workloads` and use `approval: auto`.
3. Replace the upstream fields, choose a duration and select [delivery modes](/access-proxy/modes). Keep secrets out of the file. A `credential` field holds a name.
4. Check it. Neither command needs a cluster, a sign-in or a credential.

```sh
telltale access policies validate http.yaml
telltale access policies explain http.yaml --json
```

For the [HTTP example](/access-proxy/http), look for the role `invoice-reader` with target `http`, approval `self`, duration `45m` and access `remote-proxy`. Keep policies in Git. Then give them to your broker [on Cloudflare](/access-proxy/broker-cloudflare#change-a-policy) or [on Kubernetes](/access-proxy/broker-kubernetes#5-add-a-policy).

## Check a Kubernetes role

Suppose engineers need up to 30 minutes of administrator access to a staging cluster. A second person from the platform team must approve each request. Save this as `staging.yaml`.

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata:
  name: staging
spec:
  principals:
    - provider: google
      claims:
        groups: engineering@example.com
  roles:
    - name: staging-admin
      kubernetes:
        cluster: staging
        clusterRole: cluster-admin
      privileged: true
      approval: two-man
      approvers:
        - claims:
            groups: platform-owners@example.com
      maxDuration: 30m
      access: [local-proxy]
```

```sh
telltale access policies validate staging.yaml
telltale access policies explain staging.yaml
```

`validate` prints the policies that passed. It rejects unknown fields, invalid role combinations, invalid Cedar policies and CEL expressions that fail to compile. Try removing `privileged: true`. Validation rejects the role because `cluster-admin` can do everything in the cluster.

`explain` runs the same checks and prints one row per role. For `staging-admin`, look for target `k8s` (the `kubernetes` field in YAML), callers `people`, approval `two-man`, access `local-proxy` and a maximum duration of `30m`. The row summarizes the role. Check the YAML for the exact requester and approver groups.

Both commands accept multi-document YAML files. To inspect the Kubernetes CustomResourceDefinition, run `telltale access policies crd`. See the [CLI reference](/access-proxy/reference) for input formats and output fields. This role is an example for a review. It [can't be used yet](/access-proxy/concepts#what-works-today), since it needs two people and a local proxy.

## Choose who can request a role

Set `spec.callers` to `people` (the default) or `workloads`. Use separate policies for the two groups. A caller must match every condition in at least one `spec.principals` entry. In the example, both the Google provider and the engineering group must match.

Give each role one approval mode and a name that no other role has, in any policy of the same broker. Credentials name only the role, so AWS and Kubernetes could not tell two apart. Every mode except `auto` requires a reason for the request and a `maxDuration` in the policy. Durations range from `1m` to `12h`.

| Approval | Who must agree |
| --- | --- |
| `auto` | No manual approval. This is the only mode for workloads. |
| `self` | The requester. |
| `self-2fa` | The requester with a second factor. |
| `two-man` | The requester and a different person matching `approvers`, both with a second factor. |

Privileged roles for people require `self-2fa` or `two-man`. For emergency access, set `emergency: true`, use `self-2fa`, name the people to notify in `approvers` and limit the duration to at most `1h`.

## Choose how tools get access

Each role has exactly one target. List the allowed delivery methods in `access`, with the default first.

| Target | Allowed delivery methods |
| --- | --- |
| `github.app`, `aws`, `gcp.serviceAccount` | `remote-proxy`, `local-proxy`, `install`, `install-auto` |
| `kubernetes` | `local-proxy`, `install`, `install-auto` |
| `anthropic`, `openai`, `cloudflare`, `mcp`, `http` | `remote-proxy` only |
| `oidc` | `install` only |
| `github.team`, `github.orgRole`, `gcp.roles` | Omit `access`. These roles elevate a person's own account. |

Not all of these work yet. Today a role opens with `install`, or with `remote-proxy` for the targets that have nothing else, and with the approval `auto` or `self`. See [what works today](/access-proxy/concepts#what-works-today).

A remote proxy adds the credential at the gateway. A local proxy adds it in the laptop agent. With `install`, one command gets the credential directly. With `install-auto`, tool helpers keep it for the grant's lifetime. Workloads cannot use `local-proxy`, `install-auto` or personal account elevation.

## Name GitHub repositories

To give a role to a GitHub Actions job, name its repository. Then have `telltale` write down the IDs too:

```yaml
principals:
  - provider: github-actions
    claims:
      repository: acme/shop
      ref: refs/heads/main
```

```sh
telltale access policies pin broker.yaml policies/
```

This looks up `acme/shop` on GitHub and adds `repository_id` below the name. A job must then have both. Somebody else can take a name that you gave up, and never its ID.

It does the same wherever you name an organization or a repository:

| Where | What you write | What it adds |
| --- | --- | --- |
| `claims` of a principal, `require` of an issuer | `repository: acme/shop` | `repository_id` |
| The same | `repository_owner: acme`, or `repository: acme/*` | `repository_owner_id` |
| `subject` of a principal | `repo:acme/shop:ref:refs/heads/main` | `repository_id`, under `claims` |
| Cedar | `context.repository == "acme/shop"`, or the same with `principal.getTag("repository")` | A comparison with the ID |

- **Which files:** YAML, JSON, Cedar and TOML, such as the `ISSUERS` in a `wrangler.toml`. From a directory it takes all but the JSON files.
- **Which login:** `GH_TOKEN`, `GITHUB_TOKEN` or your login of `gh`. It must be able to see private repositories.
- **In CI:** `--check` changes nothing, and fails if an ID is missing or isn't the one that GitHub has.
- **If a name has another ID now,** the command stops. The repository may have been made again, or somebody else may have its name. Once you know, `--update` writes the new ID.
- **What it doesn't change:** `OWNER_ID` of the Cloudflare gateway, and names in Cedar that are compared with `like` or `contains`. Write those IDs yourself. In a rule that takes access away, use only the ID: the command refuses a name there.

Nothing asks GitHub while a proxy runs. A policy without IDs still works, by the names alone.

## Check which rules reach each request

Use `spec.policy` for Cedar rules shared by every role or a role's `policy` for narrower restrictions. For example, add this under `spec` to require a ticket reference in the reason for privileged requests.

```yaml
policy: |
  @id("tickets")
  forbid (principal, action == Action::"access:request", resource)
  when { resource.privileged && !(context.reason like "*OPS-*") };
```

Cedar can restrict grant actions (`access:request`, `access:approve`, `access:redeem`, `access:renew`) and individual proxy requests. CEL expressions under `transform` can change a `grant`, a proxy `request` or `response`, or the list of MCP `tools`.

If even one delivery method gives a tool the credential directly, or the role elevates a personal account, requests can bypass the proxy. Validation rejects role-specific request rules and transforms in that case. For shared request rules, either limit the role to proxies or explicitly acknowledge the gap with `unenforced: true` on the role. Review **Rules that do not reach it** in `explain` for the affected Cedar rule IDs and transforms. Grant checks still apply.
