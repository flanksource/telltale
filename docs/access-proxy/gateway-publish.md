---
description: Have the operator on Kubernetes publish the access gateway as a Cloudflare Worker, and keep it up to date.
---

# Publish the access gateway at Cloudflare

The operator that runs your [broker](/access-proxy/broker-kubernetes) can keep its access gateway at Cloudflare, from the same `AccessGateway` resource as a [gateway in the cluster](/access-proxy/gateway-kubernetes). Use this if the cluster can't have a public address for the gateway. A pod in the gateway's namespace deploys the Worker and stores its credentials.

:::warning
The credentials are then stored at Cloudflare too, in Secrets Store, also those that come from a vault. If they must not leave the cluster, run the [gateway in the cluster](/access-proxy/gateway-kubernetes).
:::

Differences from a gateway in the cluster:

- A changed policy or connection counts within about a minute, and not at once. Until then, requests for its roles are refused.
- It can't reach services of the cluster, use a certificate of its own, send more than one header with a credential, or run transforms. Roles that need one of these are left out, and the status says why.
- The gateway looks for all credentials in advance, not at the first request. So don't use a source that asks a person each time.

You need:

- Everything from [Run the access gateway on Kubernetes](/access-proxy/gateway-kubernetes) up to and including its step 3. The broker has to accept this gateway too.
- A broker that Cloudflare can reach, since the Worker reads the broker's keys.
- A Cloudflare account with the Workers Paid plan, a Secrets Store, and a zone for the address. An account can have 100 secrets, and each connection takes one.

## 1. Add the API token

Create an API token in Cloudflare for the account and the zone of the gateway. It needs **Workers Scripts Write** and **Secrets Store Write** for the account, and **Workers Routes Write** and **Zone Read** for the zone. Put it into a Secret or a vault, and add a Connection:

```yaml
apiVersion: mission-control.flanksource.com/v1
kind: Connection
metadata:
  name: cloudflare-api
  namespace: ai-gateway
spec:
  type: cloudflare
  password:
    valueFrom:
      secretKeyRef: {name: cloudflare, key: token}
```

It has no label that `connections` of the gateway picks, so no role can use it. The Worker never gets this token.

## 2. Create the gateway

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: AccessGateway
metadata:
  name: ai
  namespace: ai-gateway
spec:
  address: https://ai.example.com
  brokerRef: {name: telltale-access, namespace: telltale-access}
  connections:
    - matchLabels: {gateway: ai}
  cloudflare:
    accountId: 0123456789abcdef0123456789abcdef
    zone: example.com
    connectionRef: {name: cloudflare-api}
    secretStore: telltale
```

```sh
kubectl apply -f gateway.yaml
kubectl get accessgateways -n ai-gateway -w
```

The first time, the address can take some minutes to work. `Running` says that it answers with the version for the resources as they are now.

The Worker is called `<namespace>-<name>-access-gateway`, or as `worker` says. The gateway takes nothing over: if a Worker, an address or a secret of that name is there already, it says so and changes nothing. What it has made is in `status.cloudflare`, without any credential.

## Look after it

- **A new version that doesn't answer is taken back** after two minutes. The version before runs again, and the status has the reason. The new one is tried again after ten minutes, or once something changes.
- **A changed credential is stored within about a minute**, without a new version. One that ends is replaced five minutes before.
- **If the source of a credential is away**, the stored one goes on for 15 minutes. After that, its roles are left out and it is deleted.
- **To move the gateway** to another account, address, Worker or store, or into the cluster, delete the resource and make it again.

## Delete it

```sh
kubectl delete accessgateway ai -n ai-gateway
```

The resource stays until its Worker, address and secrets are deleted. The same is deleted if the broker no longer accepts the gateway, for which it has two minutes.

If that fails, `status` says why, such as an API token that no longer works. Correct it, or let the resource go and delete what `status.cloudflare` has by hand:

```sh
kubectl annotate accessgateway ai -n ai-gateway telltale.flanksource.com/leave-at-cloudflare=true
```

Don't delete the namespace first: that takes the token away before anything can be deleted at Cloudflare.
