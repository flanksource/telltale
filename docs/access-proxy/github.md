---
description: Give time-limited access to GitHub repositories through a GitHub App.
---

# GitHub access

## Review a patch without granting merge access

A reviewer signs in through Google with the group `engineering@example.com`, and needs to review pull request 83 in `storefront` for 45 minutes. Choose the `review` role and use "Review checkout retry logic in PR 83" as the reason. The other roles illustrate different tasks for the same audience.

### Prepare the policy

Save the following as `github.yaml` in a new working directory. In a repository checkout, you can also copy `examples/access-proxy/github.yaml`. You can [check it](/access-policies#write-a-policy) without a sign-in or a credential.

```yaml file="../../examples/access-proxy/github.yaml"
```

### Check the result

```sh
telltale access policies validate github.yaml --yaml
telltale access policies explain github.yaml --json
```

Validation prints the policy. Compare these fields from the role summary.

| Role | Target | Callers | Approval | Access | Longest |
| --- | --- | --- | --- | --- | --- |
| `review` | `github` | `people` | `self` | `remote-proxy, local-proxy` | `2h` |
| `read-source` | `github` | `people` | `self` | `install` | `1h` |
| `join-support` | `github` | `people` | `self-2fa` | `the person's own account` | `1h` |
| `emergency-owner` | `github` | `people` | `self-2fa` | `the person's own account` | `15m` |

### Use the role

To read the code now, ask for `read-source`:

```sh
telltale access request read-source --duration 45m --reason "Read checkout retry logic"
telltale access exec read-source -- git clone https://github.com/example/storefront
```

`git` uses the token for `https://github.com`, and `gh` works too. The token is limited to `storefront` and to reading, and is revoked when the command ends. The other roles are not available yet, since they need a proxy, a passkey or a change to the person's own account. `request` records the grant for `review`, waits for a passkey for `join-support`, and is refused for `emergency-owner`. Nothing can be opened with any of them. See [what works today](/access-proxy/concepts#what-works-today).

1. **Review a patch.** Not available yet. The gateway adds a token of the App `review-app` that can read the contents of `storefront` and write to its pull requests. A 45-minute request fits the two-hour cap. To use the laptop proxy instead, add `--access local-proxy`. The `no-merge` rule refuses `github:pulls/merge` through either proxy, so the request never reaches GitHub.
2. **Join the support rotation.** Not available yet. For 30 minutes of team membership, ask for `join-support` with a reason and confirm with a passkey. The person's own account joins `example/support`, and leaves it when the grant ends. There is no App token to deliver. The App role's merge restriction is scoped to that role alone.
3. **Recover organization ownership.** Not available yet. For an incident such as "OPS-417 restore owner access", `emergency-owner` makes the account an organization admin for up to 15 minutes, with a second factor. It starts at once, and everybody in the owners group is told. A 30-minute request exceeds this role's limit.

All the roles are offered to the same group. If emergency access belongs to a smaller group, move that role into a separate policy with narrower principals.

### Reproduce a validation failure

Change the delivery list on `review` only. Replace `access: [remote-proxy, local-proxy]` with `access: [remote-proxy, install]` in your copy.

```sh
telltale access policies validate github.yaml
```

```text
Error: access policy github-access: role "review": policy: @id "no-merge" decides on requests, but access install gives the credential away
```

Restore both proxy options. Removing `no-merge` would change the review requirement. Rerun validation to confirm the correction.

## Trust the broker

Create a GitHub App with the permissions that your roles list, install it on their repositories, and generate a private key for it. The broker signs with that key to get a token for each grant. Each token is limited to the repositories and permissions of the role.

Where the key is, and which App the name in `credential` stands for, depends on where the broker runs:

| Broker | App and installation | Private key |
| --- | --- | --- |
| [Cloudflare](/access-proxy/broker-cloudflare#settings) | `GITHUB_APPS` | A secret of the Worker, or a reference to 1Password |
| [Kubernetes](/access-proxy/broker-kubernetes#use-a-github-app) | A `VaultPolicy` | In Google Cloud Key Management Service (KMS), which signs for the broker. The broker never has the key. The policy also limits the repositories and permissions of every role that names it |

For a broker on Kubernetes, `telltale access github-app create` [does all of this](/access-proxy/broker-kubernetes#make-the-app-with-a-command) and prints the `VaultPolicy`. For one on Cloudflare, create the App by hand.

With `install`, the holder gets the token itself. The broker checks the grant again for each new one, at least every 15 minutes. **GitHub ends a token only after an hour**, so one that was given out can outlast a revoked grant by that long. `telltale access exec` revokes its token when the command ends. To end others at once, suspend the App's installation.

Memberships aren't available yet. They will need a separate App with write access to the organization's members, which makes it as powerful as an owner.

## GitHub fields

### App tokens

Set all three fields under `github.app`.

| Field | Meaning |
| --- | --- |
| `credential` | Name of the broker's App credential. |
| `repositories` | Nonempty list of repository names without owners. Use letters, digits, dots, underscores and hyphens. |
| `permissions` | Nonempty map of permission names to `read`, `write` or `admin`. Keys start with a lowercase letter and contain lowercase letters and underscores. |

A policy accepts all four [delivery modes](/access-proxy/modes) for App roles. Only `install` works today. GitHub makes each token for an hour, so a role that gives it away needs a `maxDuration` of at least `1h`. The example forbids merging through the proxy. Adding `install` would let a tool bypass that rule, so validation would fail. Mark `administration: write` as privileged.

### Personal accounts

Use `github.team.org` and `github.team.team` for the organization and team slug. For ownership, set `github.orgRole.org` and `github.orgRole.role` to the organization name and `admin` respectively. Only `admin` is accepted and it requires `privileged: true`. Neither form is available to workloads.
