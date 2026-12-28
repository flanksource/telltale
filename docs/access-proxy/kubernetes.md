---
description: Give time-limited access to Kubernetes clusters that trust the broker.
---

# Kubernetes access

## Investigate missing orders and escalate an incident

A Google user in `engineering@example.com` needs to trace one failed checkout in staging. They start with 20 minutes of log access. Incident OPS-417 then needs administrator privileges.

### Prepare the policy

Save the following as `kubernetes.yaml` in a new working directory. In a repository checkout, you can also copy `examples/access-proxy/kubernetes.yaml`. You can [check it](/access-policies#write-a-policy) without a sign-in or a credential.

```yaml file="../../examples/access-proxy/kubernetes.yaml"
```

### Check the result

```sh
telltale access policies validate kubernetes.yaml --yaml
telltale access policies explain kubernetes.yaml --json
```

Validation prints the policy. Compare these fields from the role summary.

| Role | Target | Callers | Approval | Access | Longest |
| --- | --- | --- | --- | --- | --- |
| `inspect-orders` | `k8s` | `people` | `self` | `local-proxy, install` | `1h` |
| `incident-admin` | `k8s` | `people` | `two-man` | `local-proxy` | `30m` |

### Use the role

```sh
telltale access request inspect-orders --access install --duration 20m --reason "Trace order 1042"
telltale access exec inspect-orders -- kubectl logs deployment/checkout -n orders
```

1. **Read logs.** The request starts at once. `exec` gives `kubectl` a kubeconfig that is gone when it ends. The role covers `orders` and `payments`, so the same command in `inventory` is forbidden.
2. **Escalate.** Ask for `incident-admin` for 15 minutes. The role is privileged, so the shared Cedar rule applies. It refuses the reason "Repair checkout". "OPS-417 repair checkout" names the incident, so the request goes to the approvers.
3. **Get it approved.** Not available yet: a request for `incident-admin` ends after 30 minutes without a grant. A different person in `platform@example.com` approves it with a passkey, and the engineer confirms with theirs. A 45-minute request would exceed the 30-minute limit.

```sh
telltale access request incident-admin --duration 15m --reason "OPS-417 repair checkout"
kubectl rollout restart deployment/checkout -n orders
```

The second command needs the local proxy, which is [not available yet](/access-proxy/concepts#what-works-today) either. With it, Telltale writes a kubeconfig for the proxy, which adds the credential to each call, and plain `kubectl` works for both roles. `inspect-orders` lists `local-proxy` first, so that will be its default. Until then, `request` takes `install`.

In the output of `explain`, look for `k8s` on both rows. The `privileged` flag marks the row that the ticket rule applies to.

### Reproduce a validation failure

Clear the namespace list on `inspect-orders`. Replace `namespaces: [orders, payments]` with `namespaces: []` in your copy.

```sh
telltale access policies validate kubernetes.yaml
```

```text
Error: access policy kubernetes-access: role "inspect-orders": k8s: namespaces is required: name each, since leaving it out must not mean all
```

Restore the two explicit namespace names. Use a separate role if another namespace needs access. Rerun validation to confirm the correction.

## Trust the broker

Tell the broker where the cluster is, by its name in your policies: in `CLUSTERS` ([Cloudflare](/access-proxy/broker-cloudflare#settings)) or with a Connection that `clusters` picks ([Kubernetes](/access-proxy/broker-kubernetes#say-where-clusters-are)). The broker itself never connects to the cluster. The cluster's API server has to reach the broker's address, to read its keys.

Add the broker to the API server's [authentication configuration](https://kubernetes.io/docs/reference/access-authn-authz/authentication/#using-authentication-configuration) as a JWT issuer. The audience is `telltale:` and the name that the cluster has in your policies, so that a token for one cluster opens no other. This needs Kubernetes 1.34 or later:

```yaml
apiVersion: apiserver.config.k8s.io/v1
kind: AuthenticationConfiguration
jwt:
  - issuer:
      url: https://access.example.com
      audiences: ["telltale:staging"]
    claimMappings:
      username: {claim: sub, prefix: "telltale:"}
      groups: {claim: groups, prefix: ""}
    userValidationRules:
      - expression: "user.groups.all(group, group.startsWith('telltale:'))"
        message: only groups of the access broker
```

The rule under `userValidationRules` has the cluster refuse any other group. The broker signs only groups that start with `telltale:`. But without the rule, whoever got hold of its signing key could sign `system:masters`, and be an administrator whatever your bindings say. They could still sign the group of any role, so bind each group to no more than its role needs.

The tokens put the caller in the group `telltale:<role name>`. Bind that group to the role that the policy names, in each of its namespaces:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: telltale-inspect-orders, namespace: orders}
subjects:
  - {kind: Group, name: "telltale:inspect-orders", apiGroup: rbac.authorization.k8s.io}
roleRef: {kind: Role, name: log-reader, apiGroup: rbac.authorization.k8s.io}
```

The cluster enforces these limits too, whatever the proxy allows. An API server remembers a token that it has accepted, so it can go on taking one for some seconds after its end. On a managed cluster that accepts no other issuer, grant a cloud role instead, such as [`roles/container.admin`](/access-proxy/gcp).

## Kubernetes fields

| Field | Meaning |
| --- | --- |
| `kubernetes.cluster` | Required cluster name in the broker. |
| `kubernetes.role` | Role in each named namespace. Requires `namespaces`. |
| `kubernetes.clusterRole` | Alternative to `role`. Mark `cluster-admin` as privileged. |
| `kubernetes.namespaces` | Optional with a cluster role. Use 1–63 lowercase letters, digits or hyphens per name, starting and ending with a letter or digit. |

Choose exactly one of `role` and `clusterRole`. A policy accepts `local-proxy`, `install` and `install-auto`. Only `install` works today. A workload can only use `install` here. The CLI reports `k8s` as the target and accepts `k8s:` as the Cedar action prefix. Use `kubernetes` in YAML. See [Record Kubernetes calls](/proxies/kubernetes) to trace a command.
