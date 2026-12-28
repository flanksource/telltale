---
description: Exchange a workload's own token for the credential of a role, with standard OAuth token exchange.
---

# Exchange a workload's token

A workload can get the credential of a role without the `telltale` program. It sends the token that its platform signed to the broker, and gets the role's credential back as an access token. This is OAuth 2.0 token exchange ([RFC 8693](https://datatracker.ietf.org/doc/html/rfc8693)), so any program that knows it can use a broker.

This page is about roles with the access `install`, whose credential the workload gets itself. For a role with `remote-proxy`, the workload gets a token for the [access gateway](/access-proxy/gateway) instead. That works in the same way, with the role's name alone as the `audience`: see [Give jobs and workloads access](/access-proxy/jobs#in-a-cluster-or-anywhere-else).

It is the same broker and the same policy as for `telltale access request`: the rules decide, the grant is in the record, and an administrator can end it.

## What can be exchanged

| | |
| --- | --- |
| Who | Workloads whose platform [the broker trusts](/access-proxy/broker#say-who-signs-for-workloads). A person's token is refused |
| Roles | Those with `approval: auto` and the access `install`. Nobody can be asked during an exchange, and a role of the [gateway](/access-proxy/gateway) needs the [other form](/access-proxy/jobs#in-a-cluster-or-anywhere-else) |
| Upstreams | [GitHub](/access-proxy/github), [Google Cloud](/access-proxy/gcp), [Kubernetes](/access-proxy/kubernetes) and [OpenID Connect](/access-proxy/oidc). A credential of AWS is three values and not one token, so ask for those with `telltale access` |

## Prepare the policy

This lets one service account of a cluster call an orders API:

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessPolicy
metadata:
  name: orders-reports
spec:
  callers: workloads
  principals:
    - provider: production
      subject: system:serviceaccount:reports:nightly
  roles:
    - name: orders-api
      oidc:
        audience: https://orders.example.com
      approval: auto
      access: [install]
```

`provider` is the name that the cluster has in the broker's list of issuers.

## Ask for the token

The workload needs a token of its own for the broker's address. In Kubernetes, that is a projected token:

```yaml
volumes:
  - name: broker-token
    projected:
      sources:
        - serviceAccountToken:
            path: token
            audience: https://access.example.com
            expirationSeconds: 3600
```

Then exchange it:

```sh
curl -s https://access.example.com/token \
  -d grant_type=urn:ietf:params:oauth:grant-type:token-exchange \
  -d subject_token_type=urn:ietf:params:oauth:token-type:jwt \
  -d audience=role:orders-api \
  --data-urlencode subject_token@/var/run/secrets/broker/token
```

```json
{"access_token":"…","issued_token_type":"urn:ietf:params:oauth:token-type:access_token","token_type":"Bearer","expires_in":899}
```

The address is `token_endpoint` in `/.well-known/openid-configuration` and `/.well-known/oauth-authorization-server`. `expires_in` is never more than the credential has left. Exchange again shortly before it ends.

| Parameter | Value |
| --- | --- |
| `grant_type` | `urn:ietf:params:oauth:grant-type:token-exchange` |
| `subject_token` | The workload's token, whose audience is the broker's address |
| `subject_token_type` | `urn:ietf:params:oauth:token-type:jwt` |
| `audience` | `role:` and the name of the role |
| `requested_token_type` | Leave it out, or `urn:ietf:params:oauth:token-type:access_token` |

`actor_token`, `resource`, `scope`, a client's secret and an `Authorization` or `DPoP` header are refused, because the token would not be what they ask for. Other parameters are ignored, as OAuth requires.

## Use it in a program with commons-db

A program that takes `valueFrom` of commons-db does the exchange by itself, and keeps the token until shortly before it ends:

```yaml
valueFrom:
  oidc:
    identity:
      audience: https://access.example.com
      serviceAccount:
        name: nightly
    exchange:
      issuer: https://access.example.com
      audience: role:orders-api
```

## What is recorded

With `role:` before the name, the first exchange makes a grant for an hour, or for the role's `maxDuration` if that is shorter. Later exchanges use the same grant while enough of it is left. So a program that needs a new credential every 14 minutes makes about 25 grants a day, and each exchange is a `redeemed` or `renewed` event of its grant. Without `role:`, each exchange makes a new grant, for 15 minutes at most.

- **The rules are asked each time.** If a rule forbids `access:renew`, or the role isn't offered any more, the next exchange is refused.
- **Another role is another grant.** If what the role opens changes, the next exchange makes a new grant.
- **A grant that somebody else ends stays ended.** Until its time would have been up, which is an hour at most, exchanges for that role are refused. Change the policy to stop a workload for longer. A workload that ends its own grant can exchange again.
- **A credential can't be called back.** After you end a grant, the last one is good for up to 15 minutes. A token of GitHub works for an hour at GitHub, although `expires_in` says at most 15 minutes.

## When something fails

The answer has an OAuth `error`, and the broker's log has a line with the event `exchange` for each request, with the reason. It never has a token.

| Status and `error` | What to do |
| --- | --- |
| 400 `invalid_request` | The token isn't for the broker's address, has ended, or is from a platform that the broker doesn't know. The text says so if a parameter is the reason |
| 400 `invalid_target` | The role isn't offered to this workload, needs approval, gives no single token, or its grant was ended |
| 400 `unsupported_grant_type` | The broker is older than the exchange. Upgrade it |
| 503 `temporarily_unavailable` | The broker can't read the platform's keys now. Try again |
| 502 `server_error` | The upstream gave no credential. The broker's log says why |
