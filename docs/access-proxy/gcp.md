---
description: Give time-limited access to Google Cloud through a service account.
---

# Google Cloud access

## Separate a report export from administrative work

An engineer in the Google group `engineering@example.com` needs to export a weekly report. Start with a 40-minute request for `reporting` and the reason "Prepare the weekly usage report". Compare the other three roles before deciding whether a human account needs additional permissions.

### Prepare the policy

Save the following as `gcp.yaml` in a new working directory. In a repository checkout, you can also copy `examples/access-proxy/gcp.yaml`. You can [check it](/access-policies#write-a-policy) without a sign-in or a credential.

```yaml file="../../examples/access-proxy/gcp.yaml"
```

### Check the result

```sh
telltale access policies validate gcp.yaml --yaml
telltale access policies explain gcp.yaml --json
```

Validation prints the policy. Compare these fields from the role summary.

| Role | Target | Callers | Approval | Access | Longest |
| --- | --- | --- | --- | --- | --- |
| `reporting` | `gcp` | `people` | `self` | `install, install-auto` | `1h` |
| `project-admin` | `gcp` | `people` | `two-man` | `the person's own account` | `30m` |
| `folder-logs` | `gcp` | `people` | `self` | `the person's own account` | `1h` |
| `org-audit` | `gcp` | `people` | `self-2fa` | `the person's own account` | `1h` |

### Use the role

```sh
telltale access request reporting --duration 40m --reason "Prepare the weekly usage report"
telltale access exec reporting -- sh -c 'curl -H "Authorization: Bearer $GOOGLE_OAUTH_ACCESS_TOKEN" https://bigquery.googleapis.com/bigquery/v2/projects/example-prod/datasets'
```

The other three roles are not available yet: `request` records the grant, or waits for a passkey, but nothing can be opened with it. See [what works today](/access-proxy/concepts#what-works-today).

1. **Export a report.** The command gets a token of `reporting@example-prod.iam.gserviceaccount.com` with the BigQuery read-only scope for up to 15 minutes, in `CLOUDSDK_AUTH_ACCESS_TOKEN` and `GOOGLE_OAUTH_ACCESS_TOKEN`. A tool that reads only application default credentials, such as Google's client libraries, does not find it there. With `install-auto`, which is not available yet, the tool's helper renews the token until the grant ends. The 40-minute request fits the one-hour limit. The service account still needs the relevant dataset permissions.
2. **Repair a project.** For a 20-minute cluster repair in `example-prod`, ask for `project-admin`. A different person in `platform@example.com` must approve. The engineer's own account then has `roles/container.admin`, and `gcloud` works as usual. A 40-minute request would exceed the 30-minute maximum.
3. **Read folder logs.** For a one-hour investigation, `folder-logs` names folder `123456789012` and `roles/logging.viewer`. Supply a reason. The engineer's own account gets the role.
4. **Audit the organization.** For a 15-minute audit, `org-audit` uses the custom `Auditor` role in the specified organization. The requester confirms with a passkey.

The final three rows all show the person's own account. Inspect the YAML to distinguish their scopes. Only the reporting row gives away a credential.

In the design, each role on a person's own account is an IAM binding with a condition that ends it, so Google removes the access on time even if the broker is down.

### Reproduce a validation failure

Replace the role list on `project-admin`. Replace `roles: [roles/container.admin]` with `roles: [roles/owner]` in your copy.

```sh
telltale access policies validate gcp.yaml
```

```text
Error: access policy gcp-access: role "project-admin": gcp: roles: Google cannot limit roles/owner in time; name predefined or custom roles
```

Restore `roles/container.admin` for the cluster repair. Keep the privileged flag and the independent approver requirement. Rerun validation to confirm the correction.

## Trust the broker

For service accounts, enable three APIs in the project that will have the provider: Identity and Access Management (IAM), Security Token Service, and IAM Service Account Credentials. Then add the broker as a provider in workload identity federation, and name that provider in the broker's `GCP_PROVIDER` ([Cloudflare](/access-proxy/broker-cloudflare#settings)) or `gcpProvider` ([Kubernetes](/access-proxy/broker-kubernetes#use-the-operator)). Then give `roles/iam.workloadIdentityUser` on each account in your policies to the subjects that may use it. A subject is `role:<role name>:<email>`, such as `role:reporting:ada@example.com`. To allow everybody who has the role, map an attribute of the provider to the part of `google.subject` before the email, and name that.

Roles on a person's own account aren't available yet. For them, the broker will need permission to change IAM policies. Limit it to the roles in your policies with a condition on `modifiedGrantsByRole`. Give that conditional role to a group that contains the broker, since a principal that holds it directly could remove the condition. Never list a role that can change IAM.

## Look up people's groups

A policy that names a Google group needs the broker to know who is in it. Google's sign-in does not say, so the broker asks as a service account that can only read groups. It asks at each sign-in and each time a person's token is used, so leaving a group counts at once. If Google does not answer, nobody gets access.

1. Enable the Cloud Identity API in a project, beside the three APIs [above](#trust-the-broker), and create a service account there. Give it no IAM role and no key.
2. As a super administrator, open **Account > Admin roles > Groups Reader** in the Google Admin console and assign the role to the service account. It needs no domain-wide delegation.
3. Add the broker as a provider in workload identity federation. The broker asks with the subject `service:groups`. Give that subject `roles/iam.workloadIdentityUser` on this service account, and no other subject.
4. Name the service account and the provider in the broker's `GOOGLE_GROUPS` ([Cloudflare](/access-proxy/broker-cloudflare#settings)) or `googleGroups` ([Kubernetes](/access-proxy/broker-kubernetes#use-the-operator)).

Only direct membership counts. A person in `oncall@example.com` is not in `engineering@example.com` because one group contains the other.

## Google Cloud fields

### Service account

Set `gcp.serviceAccount.email` to a service account address ending in `.gserviceaccount.com` and `scopes` to a nonempty list of HTTPS OAuth scope URLs. Omit `project`, `folder`, `organization` and `roles`. The service account has its own IAM permissions. A policy accepts all four [delivery modes](/access-proxy/modes). Only `install` works today.

### Personal IAM roles

A policy can have these, but [nothing opens with them yet](/access-proxy/concepts#what-works-today).

Omit `access` and choose exactly one scope. Supply a project ID in `gcp.project` (6–30 lowercase letters, digits or hyphens, starting with a letter and ending with a letter or digit), or a quoted numeric ID in `gcp.folder` or `gcp.organization`.

List at least one role in `gcp.roles`. Use `roles/NAME`, `projects/PROJECT/roles/NAME` or `organizations/NUMBER/roles/NAME`. A role containing `admin` in any case requires `privileged: true`.

The validator rejects `roles/owner`, `roles/editor` and `roles/viewer` because the grant needs an expiry condition. It also rejects roles that could let a holder retain access by changing permissions. These are `roles/admin`, `roles/iam.securityAdmin` and the four `roles/resourcemanager.` roles ending in `projectIamAdmin`, `folderAdmin`, `folderIamAdmin` or `organizationAdmin`.
