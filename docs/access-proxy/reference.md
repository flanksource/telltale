---
description: How access policies and the telltale access commands behave.
---

# AccessPolicy and CLI reference

The complete list of flags is in the [command line reference](/reference/cli), and every field in the [AccessPolicy resource](/reference/resources/accesspolicy). This page says how they behave.

## Commands

| Command | Result |
| --- | --- |
| `telltale access login` | Signs in with your browser, for up to 12 hours. |
| `telltale access list` | Lists the roles you can have, with how each is approved and delivered. |
| `telltale access types` | Shows what a role can open, and what a command gets for it. Needs no sign-in. |
| `telltale access request <role>...` | Asks for one or more roles, and waits for approval if they need it. Warns when the grant [opens nothing yet](/access-proxy/concepts#what-works-today). |
| `telltale access exec <role>... -- <command>` | Runs one command with the credentials of roles, or through the gateway for those with `remote-proxy`. |
| `telltale access env <role>...` | Prints the same as environment variables, for a shell. Not for Kubernetes or several AWS roles, which need a file. |
| `telltale access status` | Shows your grants and requests, and when each ends. |
| `telltale access revoke <role>` | Ends your grants and requests of a role early. Give the ID of one, from `status`, to end only that. |
| `telltale access status --person <email>` | For administrators. Shows what a person has, with the ID of each device. `--device` is for one device, and `--all` for everybody. |
| `telltale access revoke --grant <id>` | For administrators. Ends anybody's grant or request. |
| `telltale access revoke --person <email>` | For administrators. Ends the sign-ins, grants and requests of a person. `--device <id>` does it for a device, and both together for a person on that device. |

These are for whoever runs a broker. In a terminal, each `create` asks for the flags that you leave out, shows what it will make, and asks whether to. `--yes`, or `--apply` for `github-app`, answers that. Every call that it makes is shown with its options, and secrets never are.

| Command | Result |
| --- | --- |
| `telltale access serve` | Runs a broker on Kubernetes, with the policies of its namespace. See [Deploy it yourself](/access-proxy/broker-kubernetes#deploy-it-yourself). |
| `telltale access operator` | Runs a broker for each `AccessBroker` resource. See [Use the operator](/access-proxy/broker-kubernetes#use-the-operator). |
| `telltale access signing-key create` | Makes the key that a broker signs with, and puts it into a file that SOPS encrypts. Replaces one that is there. See [Make a signing key](/access-proxy/broker#make-a-signing-key). |
| `telltale access oauth-client create google` | Makes a client for people to sign in with, in a Chrome window, and puts its secret into such a file. See [Make a sign-in client](/access-proxy/broker#make-a-sign-in-client). |
| `telltale access oauth-client create github` | Makes a GitHub App for people to sign in with. An access broker can't use it. |
| `telltale access github-app create` | Makes a GitHub App whose key only Google Cloud KMS has, for a broker on Kubernetes. Shows its steps, and does them once you agree, or with `--apply`. See [Make the App with a command](/access-proxy/broker-kubernetes#make-the-app-with-a-command). |

`login` takes the address of the broker from `--broker`, then from `TELLTALE_ACCESS_BROKER`, and otherwise uses the last one. The sign-in is kept in the macOS keychain, and on Linux in `~/.config/telltale/access-session.json`, which only you can read.

`request` takes these flags.

| Flag | Meaning |
| --- | --- |
| `--duration` | Required. How long you need it in whole minutes, such as `20m`, up to the role's `maxDuration`. |
| `--reason` | Why you need it. Required unless approval is `auto`. |
| `--access` | One of the role's [delivery modes](/access-proxy/modes). By default, the first in the policy that gives you something to use. |

`request` goes on waiting while the broker does not answer, until the request itself is over.

`--person` takes an email or a subject. Administrators are those that the [broker's settings](/access-proxy/broker#see-and-end-what-people-have) name.

`exec` and `env` take `--variable`, for MCP, HTTP and OpenID Connect roles. Give `NAME` for a single role, or `role=NAME` once for each.

`exec` and `env` use the grant that you have now on this device, and the one that lasts longest if there are more. A grant whose role has changed since you asked gives no credential. `status` shows whether a grant is for this device under **Here**, and whether its role has changed under **Changed**. Their credential lasts up to 15 minutes, and never longer than the grant.

- For AWS, the command gets the credential in `AWS_ACCESS_KEY_ID` and the variables beside it, with its end in `AWS_CREDENTIAL_EXPIRATION`. Others that lead to a different sign-in or account, such as `AWS_PROFILE`, are removed.
- For Kubernetes, `exec` sets `KUBECONFIG` to a file that only you can read, and deletes it when the command ends.
- For GitHub, it gets `GH_TOKEN` and `GITHUB_TOKEN`, and `git` uses the token for `https://github.com`. SSH remotes are not covered. `exec` revokes the token when the command ends.
- For Google Cloud, it gets `CLOUDSDK_AUTH_ACCESS_TOKEN` for `gcloud` and `GOOGLE_OAUTH_ACCESS_TOKEN` for Terraform. Tools that read only application default credentials are not covered.
- For OpenID Connect, it gets the token in the variable that you name.
- For Anthropic, OpenAI and Cloudflare, it gets the address and key variables of their own tools. For MCP and HTTP, it gets `NAME_URL` and `NAME_TOKEN`. With `exec`, these lead to an address on your machine that stops working when the command ends. With `env`, they lead to the gateway itself, and the token lasts up to 15 minutes.
- `exec` exits with the code of the command. Ctrl+C and Ctrl+\ go to the command.

## Policy commands

These read local files. They need no sign-in and grant nothing.

| Command | Input and result |
| --- | --- |
| `telltale access policies validate <path>` | Decodes each document, checks role constraints and Cedar scopes, compiles CEL expressions and prints the policies on success. |
| `telltale access policies explain <path>` | Runs the same validation and prints one summary per role in document order. |
| `telltale access policies crd` | Takes no path. Writes the namespaced Kubernetes CustomResourceDefinition as YAML to standard output. |

Give a file with one or more YAML documents separated by `---`, or a directory to read each `.yaml` file directly in it. Hidden files are skipped. Each document must be an AccessPolicy. Unknown fields, duplicate YAML keys and empty inputs fail validation.

```sh
telltale access policies validate examples/access-proxy/github.yaml --yaml
telltale access policies explain examples/access-proxy --json
telltale access policies crd
```

Use `--json`, `--yaml`, `--csv` or `--markdown` for structured or shareable output from the first two commands. Run either command with `--help` for the complete list of global formatting flags. The CRD describes the resource shape. Run validation as well to check constraints across fields.

## Explanation fields

| JSON key | Meaning |
| --- | --- |
| `policy`, `role` | Policy and role names. |
| `target` | Upstream identifier. Kubernetes appears as `k8s`. |
| `callers`, `approval` | Resolved caller type and required approval mode. |
| `access` | Comma-separated delivery methods in preference order, or `the person's own account`. |
| `maxDuration` | Configured duration, shown as **Longest**. Empty if omitted. |
| `privileged`, `emergency` | Boolean flags on the role. |
| `unenforced` | Comma-separated shared request rule IDs and the word `transform` when applicable. Empty when none are skipped. |

## Document fields

| Field | Type | Meaning |
| --- | --- | --- |
| `apiVersion` | string | Required. Use `telltale.flanksource.com/v1alpha1`. |
| `kind` | string | Required. Use `AccessPolicy`. |
| `metadata.name` | string | Required nonblank policy name. Standard Kubernetes object metadata is accepted. |
| `spec.description` | string | Optional explanation of the audience and purpose. |
| `spec.callers` | string | `people` by default or `workloads`. A policy covers one caller type. |
| `spec.principals` | list | Required. One or more selectors. Matching any entry offers every role in the policy. |
| `spec.roles` | list | Required. One or more [roles](#role-fields). |
| `spec.policy` | string | Optional Cedar rules shared across roles. |
| `spec.transform` | object | Optional [CEL expressions](/access-proxy/rules) shared across roles. |

## Principal selectors

Both `principals` and `approvers` use these fields. Supply at least one selector per entry. All conditions within the entry must match.

| Field | Type | Match |
| --- | --- | --- |
| `provider` | string | Exact provider name or issuer identifier. |
| `subject` | string | Exact subject or Go path glob. A wildcard does not cross a slash. |
| `claims` | string map | Every named claim must match its pattern. For a list, one matching string in the list is enough. |
| `anyAuthenticated` | boolean | Accept any authenticated identity of the selected caller type. May be restricted by `provider`. Cannot be combined with `subject` or `claims`. |

For example, this fragment under `spec` matches members of one Google group or one named subject from a different provider.

```yaml
principals:
  - provider: google
    claims: {groups: engineering@example.com}
  - provider: staff
    subject: "support/on-call"
```

## Role fields

Each item in `spec.roles` has the fields below and exactly one [upstream field](/access-proxy/). Put the upstream directly beside `name`.

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string | Required, unique among all policies of a broker, because credentials name only the role. The broker refuses a role whose name two policies share. Use 1–64 lowercase letters, digits or hyphens. Start and end with a letter or digit. |
| [Upstream](/access-proxy/) | object | Set exactly one of `github`, `aws`, `gcp`, `kubernetes`, `anthropic`, `openai`, `cloudflare`, `mcp`, `http` or `oidc`. Each upstream page lists its required fields. |
| `description` | string | Optional purpose of this role. |
| `privileged` | boolean | Defaults to false. Required for certain administrative targets. People need `self-2fa` or `two-man` when true. |
| `approval` | string | Required. Choose `auto`, `self`, `self-2fa` or `two-man`. Workloads require `auto`. |
| `approvers` | list | Required for `two-man` or emergency notification. Rejected in all other cases. |
| `access` | string list | Required for delivered credentials. List distinct [modes](/access-proxy/modes), default first. Omit for account elevation. Workloads cannot use personal accounts, `local-proxy` or `install-auto`. |
| `maxDuration` | string | Go duration such as `1h30m`, from `1m` through `12h`. Required except for `auto`, where omission leaves the 12-hour grant ceiling. |
| `emergency` | boolean | Defaults to false. Requires `self-2fa`, notification recipients and a maximum of `1h`. |
| `unenforced` | boolean | Defaults to false. Set true only to acknowledge shared request rules or transforms that cannot reach this role. |
| `policy` | string | Optional Cedar rules for this role. |
| `transform` | object | Optional CEL expressions for this role. Empty transform objects are rejected. |

## Public URLs

HTTP and MCP require HTTPS with a named host. Omit user information and fragments. IP addresses, single-label hosts, numeric-leading final labels and the suffixes `.local`, `.localhost`, `.internal` and `.arpa` are rejected. This is a syntax check. It does not resolve the hostname or contact the service.
