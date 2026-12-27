# Set up Access Proxy

## Use a role

You need the [Telltale CLI](/getting-started), the address of your access broker and an account that a policy names.

### Sign in

```sh
telltale access login --broker https://access.example.com
```

After the first time, `telltale access login` is enough. Your browser opens Google's sign-in. A sign-in lasts up to 12 hours and belongs to this device.

Not available yet: the first time, you also add a passkey, which another person has to confirm. Roles that need a second factor ask for it. Until then, a request for a role with the approval `self-2fa` or `two-man` ends after 30 minutes without a grant.

### Ask for access

List the roles you can have, then ask for one. This uses the policy of the [Kubernetes guide](/access-proxy/kubernetes).

```sh
telltale access list
telltale access request inspect-orders --access install --duration 20m --reason "Trace order 1042"
```

Every role except an `auto` one needs a reason. If somebody else has to approve, the command waits for them. A request that nobody approves ends after 30 minutes.

### Use it

With `install`, one command gets the credential:

```sh
telltale access exec inspect-orders -- kubectl logs deployment/checkout -n orders
```

This works for [Kubernetes](/access-proxy/kubernetes) and [AWS](/access-proxy/aws).

#### Through a proxy

Not available yet. A grant for a proxy mode opens nothing for now, and `request` warns of that.

With a proxy mode, use your tools as before. Telltale points them at the proxy, which adds the credential.

| Tool | How it reaches the proxy |
| --- | --- |
| `kubectl` | A kubeconfig for the proxy |
| `git` | `url.<proxy>.insteadOf` in the Git configuration |
| AWS CLI and SDKs | `AWS_ENDPOINT_URL`, with placeholder keys |
| Anthropic and OpenAI SDKs | Their base URL variables |
| MCP clients | The address of the server on the gateway |

### Give it back

Access ends by itself. Its time runs from when everybody has agreed. To end it sooner:

```sh
telltale access status
telltale access revoke inspect-orders
```

This ends every grant and request that you have of the role.

## End what somebody else has

Administrators of the policies can see and end the grants of others. The broker records who did it. To find a device, look at the grants of its owner:

```sh
telltale access status --person ada@example.com
telltale access revoke --device <device from status>
```

If your terminal cuts the IDs off, add `--json`. `revoke --person` does the same for all devices of a person, and is the way when a lost device has no grant to find it by. Both also end the sign-ins, so that nothing can be renewed. `revoke --grant <id>` ends one grant alone. A credential that was given out before lasts up to 15 minutes more.

Whoever can still sign in with Google can sign in again. When somebody leaves or an account is stolen, suspend it there first.

## Approve a request

Not available yet. The broker has no passkeys, no approval page and no notices.

An approver gets a notification on their phone, and a link in Slack. Both open the approval page, which shows who is asking, for what, why and for how long. Approve it with a passkey, shorten it or deny it. Approving is only possible on that page, and never for your own request. The policy is checked again at that moment.

## Give a CI job access

A job exchanges the token that GitHub signs for it for one from the broker, so the repository stores no secret. The commands above are for people only. For now, a job has to call the [broker's API](https://github.com/flanksource/telltale/blob/main/pkg/access/broker/api/api.go) itself, and gets credentials only for AWS, Kubernetes and GitHub App roles with `install`. Write a policy with `callers: workloads` that names the repository and branch. The [OpenAI](/access-proxy/openai) and [Cloudflare](/access-proxy/cloudflare) guides have examples.

## Write a policy

1. Choose [an upstream](/access-proxy/) and copy its example into a new YAML file.
2. Change `metadata.name` and match your identity provider with `spec.principals`. For a job, set `callers: workloads` and use `approval: auto`.
3. Replace the upstream fields, choose a duration and select [delivery modes](/access-proxy/modes). Keep secrets out of the file. A `credential` field holds a name.
4. Check it. Neither command needs a cluster, a sign-in or a credential.

```sh
telltale access policies validate examples/access-proxy/http.yaml
telltale access policies explain examples/access-proxy/http.yaml --json
```

Look for the role `invoice-reader` with target `http`, approval `self`, duration `45m` and access `remote-proxy`. Keep policies in Git and [review each change](/access-policies).

## Trust the broker

Each upstream has to accept what the broker signs, or give it something to work with.

| Upstream | What to set up |
| --- | --- |
| [AWS](/access-proxy/aws#trust-the-broker) | An OpenID Connect provider for the broker, and roles that trust it |
| [Kubernetes](/access-proxy/kubernetes#trust-the-broker) | The broker as an issuer, and bindings for the group of each role |
| [GitHub](/access-proxy/github#trust-the-broker) | A GitHub App for tokens, and a separate one for memberships |
| [Google Cloud](/access-proxy/gcp#trust-the-broker) | Workload identity federation, and a limit on the roles it can grant |
| Anthropic, OpenAI, Cloudflare, MCP and HTTP | The secret, stored in the gateway under the name in `credential` |

:::warning
Whoever can deploy the broker or change its secrets can give themselves any role. Run it in an account of its own, with few administrators and an alert on every deployment.
:::

The broker is a Cloudflare Worker. See [how to deploy it](https://github.com/flanksource/telltale/blob/main/gateway/ACCESS.md).

## Other proxies

These work without a broker and have their own configuration.

| Goal | Guide |
| --- | --- |
| Swap a placeholder for a credential on a program's HTTP requests | [Give access without credentials](/proxies/credentials) |
| Open MCP tools to people or workloads | [MCP gateway](https://github.com/flanksource/telltale/blob/main/gateway/MCP.md) |
| Deploy to Cloudflare from GitHub Actions | [Cloudflare gateway](/cloudflare-gateway) |
