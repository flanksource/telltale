---
description: Give GitHub Actions jobs and other workloads the credentials of roles, without a stored secret.
---

# Give jobs and workloads access

A GitHub Actions job or a program in a cluster can prove who it is with a token that its platform signs. It shows that token to the broker and gets short-lived credentials for the roles that a policy gives it. The repository and the cluster store no secret, and the job doesn't need to know how each service is set up.

You need a broker that [knows who signs for your workloads](/access-proxy/broker#say-who-signs-for-workloads), and a [policy](/access-policies) with `callers: workloads`. The [Cloudflare](/access-proxy/cloudflare) and [OpenAI](/access-proxy/openai) guides have examples. In the policy, name the repository and the branch, or any job in your organization can have the role.

## In GitHub Actions

Use the action `flanksource/telltale/actions/access`, and name the roles:

```yaml
permissions:
  contents: read
  id-token: write
steps:
  - uses: flanksource/telltale/actions/access@REPLACE
    with:
      broker: https://access.example.com
      roles: |
        migrate-database
  - run: npx wrangler d1 migrations apply storefront --remote
```

Put the tag of a release newer than v0.0.53 in place of `REPLACE`. To pin a commit instead, also set `version`. Later steps get the variables that each service's own tools read, such as `CLOUDFLARE_API_BASE_URL` and `CLOUDFLARE_API_TOKEN`. `telltale access types` lists them all.

| Input | Contents |
| --- | --- |
| `broker` | Required. The broker's address |
| `roles` | Required. Names of the roles, one to a line |
| `duration` | How long the job needs them, 15 minutes by default |
| `reason` | Why, for the broker's log. By default the repository and the run |
| `variables` | Names for the credentials of roles that have none of their own, such as `oidc`, one `role=NAME` to a line |
| `version` | The release of `telltale` to download. You need it unless you take the action by a release's tag |
| `telltale` | Path of a `telltale` that the runner already has. Nothing is downloaded |

What the action does:

- **It masks each value in the log** before any other step can use it. Files, such as a kubeconfig, go into the runner's temporary directory, where only the runner's user can read them.
- **It gives everything back** when the job ends, also if the job fails. A token from the gateway can work for up to 15 minutes after that.
- **It gives all the roles or none.** If one is refused, the step fails, and no variable is set.
- **It refuses variables that conflict.** If the job already sets one that a tool may use instead, such as `CLOUDFLARE_API_KEY`, the step fails and names it.

Most credentials last up to 15 minutes, whatever the `duration`. In a longer job, use the action again just before the step that needs them.

Every later step of the job can read the variables, also those of actions by others. Put a deployment in a job of its own.

## In a cluster, or anywhere else

The broker takes part in the standard OAuth 2.0 token exchange ([RFC 8693](https://www.rfc-editor.org/rfc/rfc8693)), so a program needs no code for Telltale. As described here, it works for roles with `remote-proxy` and the approval `auto`. For a role with `install`, put `role:` before its name, and see [Exchange a workload's token](/access-proxy/exchange).

```sh
curl -sf https://access.example.com/token \
  -d grant_type=urn:ietf:params:oauth:grant-type:token-exchange \
  -d subject_token_type=urn:ietf:params:oauth:token-type:jwt \
  --data-urlencode subject_token@/var/run/secrets/tokens/access \
  -d audience=migrate-database
```

The `audience` is the name of the role. The answer has an `access_token`, and `expires_in` with how many seconds it lasts, up to 900. Send it as a bearer token to the role's address on the [access gateway](/access-proxy/gateway), which is the gateway's address and the role's name, such as `https://access-gateway.example.com/migrate-database`. Exchange again for the next one. Each exchange is a grant of its own.

In Kubernetes, mount a token for the broker into the pod:

```yaml
volumes:
  - name: access
    projected:
      sources:
        - serviceAccountToken:
            audience: https://access.example.com
            path: access
```

## When something fails

| What you see | What to do |
| --- | --- |
| `GitHub gives this job no token` | Add `id-token: write` to the job's `permissions`. Pull requests from forks can't have it |
| `there is no role "…" for you`, or `invalid_target` | Compare the policy's `principals` with the job. A job with an `environment` has another subject than one without |
| `the token is not accepted`, or `invalid_request` | The broker doesn't know the issuer, or the token is for another audience or has expired |
| `the job sets …` | Remove that variable from the job or the workflow |
| `set version to a release of telltale` | You take the action by a commit or a branch. Set `version` |
