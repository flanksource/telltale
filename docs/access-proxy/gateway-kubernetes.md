---
description: Run the access gateway in a cluster with an AccessGateway resource, and give it credentials with Connection resources.
---

# Run the access gateway on Kubernetes

The operator that runs your [broker](/access-proxy/broker-kubernetes) can run its access gateway too. An `AccessGateway` resource says which broker it belongs to and which credentials it may use. The credentials are `Connection` resources, which can take them from a Secret, a vault or the broker itself.

Read [Run the access gateway](/access-proxy/gateway) first for what the gateway does with a request.

:::warning
Give the gateway a namespace of its own. Its pods can read every Secret there, and whoever can write Connections there decides where the credentials go. It never runs in a namespace that has a broker, since it could read the broker's signing key. Don't add a broker to a namespace with a gateway either.
:::

You need:

- Kubernetes 1.30 or later, with a broker that the [operator](/access-proxy/broker-kubernetes#use-the-operator) runs. A broker on Cloudflare needs a gateway on Cloudflare that you [deploy by hand](/access-proxy/gateway).
- An `https` address for the gateway, with a certificate that your people's tools trust.
- The resource type `Connection`, which comes with Mission Control. Without Mission Control, the [Helm chart](/server/helm#access-gateway) makes it with `connections.installCRD=true`.

:::note
Some versions of Mission Control have a `Connection` that only knows Secrets and ConfigMaps. `kubectl apply` then refuses `valueFrom.oidc` and `valueFrom.connection` as unknown fields.
:::

## 1. Let the operator look after the namespace

The operator needs the gateway's namespace, its rights there, and three roles that it can give without having them itself. The [example of the operator](/access-proxy/broker-kubernetes#2-install-the-operator) has all of it for the namespace `ai-gateway`. With the Helm chart, make the namespace and set `accessBroker.operator.namespaces={ai-gateway}`.

## 2. Have the broker accept it

Set both fields in the `AccessBroker`:

```yaml
spec:
  accessGateway: https://ai.example.com
  accessGatewayNamespace: ai-gateway
```

A gateway can read its broker's policies, so the operator runs none that the broker doesn't name. The address alone isn't enough, because everybody can see it.

## 3. Add the connections

A role in a policy names its `credential`. Here, that is the name of a `Connection` in the gateway's namespace. This one is for the role of the [Anthropic guide](/access-proxy/anthropic):

```yaml
apiVersion: mission-control.flanksource.com/v1
kind: Connection
metadata:
  name: writing-key
  namespace: ai-gateway
  labels: {gateway: ai}
spec:
  anthropic:
    apiKey:
      valueFrom:
        secretKeyRef: {name: anthropic, key: api-key}
```

The gateway sends a credential only to the address of its Connection. For a role with a `url`, that `url` has to be the same address or below it.

### Where a credential can come from

| In `valueFrom` | Where it is | Is it stored in the cluster? |
| --- | --- | --- |
| `secretKeyRef`, `configMapKeyRef` | A Secret or ConfigMap of the gateway's namespace | Yes |
| `connection` | A plugin, such as the [Telltale vault](#take-a-credential-from-the-vault) | No |
| `oidc` | Nowhere: the gateway [exchanges its own identity](#store-no-credential-at-all) for a token at the broker | No |

The gateway looks for a credential when the first request needs it, and not when it starts. It keeps it in memory until shortly before it ends, or for a minute if it has no end. If the service answers 401, the gateway looks again for the next request, but not more than every 10 seconds. After a failure it waits for 10 seconds too, so that a person who has to approve is not asked for each request.

The gateway refuses a Connection that has a credential written into it, skips the check of certificates, or has a field that it doesn't know.

### Take a credential from the vault

An [offline hub](/vault#keep-a-programs-secrets-in-an-offline-hub) can keep the credential, so that nothing is stored in the cluster:

```yaml
spec:
  anthropic:
    apiKey:
      valueFrom:
        connection: connection://telltale-vault/acme/anthropic
```

The gateway signs in to the hub with a token from the broker. Say where the hub is, and which role gives that token:

```yaml
kind: AccessGateway
spec:
  vault:
    hub: https://hub.example.com
    role: hub-reader
```

The broker needs this cluster in its [`issuers`](/access-proxy/broker#say-who-signs-for-workloads), and a policy that lets the gateway's service account, `system:serviceaccount:ai-gateway:ai-access-gateway`, use the role. [Let workloads in without a tailnet](/vault#let-workloads-in-without-a-tailnet) has the hub's side.

### Store no credential at all

If your own service takes tokens that the broker signs, the gateway can get one for each role as it needs it:

```yaml
apiVersion: mission-control.flanksource.com/v1
kind: Connection
metadata:
  name: orders
  namespace: ai-gateway
  labels: {gateway: ai}
spec:
  http:
    url: https://orders.shop.svc:8443
    bearer:
      valueFrom:
        oidc:
          identity:
            serviceAccount: {tokenFile: /var/run/secrets/telltale/broker}
          exchange:
            issuer: https://access.example.com
            audience: role:orders-api
```

The file has a token of the gateway's pod that only the broker accepts. The gateway refuses to send it anywhere else. [Exchange a workload's token](/access-proxy/exchange) has the policy that this needs.

### Reach a service in the cluster

`http` and `mcp` roles can name a Service as `<service>.<namespace>.svc`, or with `.cluster.local` after it. Such a role works only if a selected Connection has the same address, also if the service needs no credential. So a policy alone can't open a service.

`http://` is allowed for these alone. For `https`, put the certificate authority of the cluster into the Connection's `tls.ca`. The gateway never reaches the Kubernetes API or the metadata service of a cloud, whatever a name resolves to.

Any other name has to lead to an address of the internet. **That includes the broker's:** if your cluster's DNS gives the broker's name a private address, such as that of an internal load balancer, the gateway refuses to read its keys, and answers 503.

## 4. Describe the gateway

Save this as `gateway.yaml`, and change it to yours. `address`, `brokerRef` and `connections` are required:

```yaml file="../../examples/access-operator/gateway.yaml"
```

| Field | Contents |
| --- | --- |
| `address` | The `https` address of the gateway, without a path |
| `brokerRef` | The name and namespace of its `AccessBroker` |
| `policies` | Which policies of the broker it serves. Leave it out for all |
| `connections` | Which Connections of its namespace it may use |
| `vault` | How it reaches a [vault](#take-a-credential-from-the-vault) |
| `kubernetes` | `replicas`, 2 by default, `serviceAccount.annotations`, and a `route` for the [Gateway API](https://gateway-api.sigs.k8s.io) |
| `cloudflare` | In place of `kubernetes`, to have the operator [publish it at Cloudflare](/access-proxy/gateway-publish) |

The entries of `policies` and `connections` are alternatives: one that matches is enough. Within an entry, everything has to match. An entry can have `matchLabels`, `matchExpressions`, `names` and, for connections, `types`. To pick everything, write `all: true`. An entry of `connections` can also name connections of a plugin in `refs`. Roles know such a connection by the last part of its reference.

```sh
kubectl apply -f gateway.yaml
kubectl get accessgateways -n ai-gateway
```

The operator makes a Deployment and a Service with the name of the resource and `-access-gateway` after it. With `route`, the certificate comes from the Secret `<name>-access-gateway-tls`, which cert-manager can make. Without it, send HTTPS traffic for the address to port 8080 of the Service. Don't let what is in front of it end long answers: AI services stream for minutes.

## See what it serves

```sh
kubectl get accessgateway ai -n ai-gateway -o yaml
```

`status.serving.roles` has each role, whether the gateway can serve it, and why not. A role that it can't serve doesn't stop the others. `status.serving.connections` has the Connections that it picked and where each credential comes from. It never has a credential.

| Reason of `Ready` | Meaning |
| --- | --- |
| `Running` | The gateway answers. Look at `serving` for its roles |
| `Starting`, `NotStarting` | Its pods aren't ready. Look at their events and log |
| `Refused` | The message says what to change. If the broker doesn't accept the gateway, or has gone, the operator takes its rights away and stops its pods. After any other mistake, a gateway that runs goes on as it was |
| `Failed` | The cluster refused something, or there is an object of that name that the operator didn't make |

## Look after it

- **Policies count at once.** The gateway follows the broker's policies, so there is nothing to deploy after a change. Clients of `telltale access exec` get a new token by themselves if the rules changed.
- **Ending a grant takes up to 15 minutes here**, as on Cloudflare: a token that was given out is good until it ends.
- **An update ends no answer that is under way**, as long as it takes less than 10 minutes. New pods are ready before old ones stop.
- **If the source of a credential is away**, requests for its roles get 503 with the reason. The other roles go on.
- **Upgrade the resource types first**, then the operator. It then upgrades brokers and gateways together.

## When something fails

| What you see | What to do |
| --- | --- |
| `Refused`: the broker does not accept this gateway | Set `accessGateway` and `accessGatewayNamespace` in the `AccessBroker`. They have to be exactly the ones in the message |
| A role isn't ready: "the gateway selects no connection" | Check the name in `credential`, and the labels of the Connection |
| A role isn't ready: "a literal value would be stored in the resource" | Move the credential into a Secret or a vault, and use `valueFrom` |
| 502, "refused the gateway's own credential" | The service doesn't accept the key. Replace it where the Connection takes it from |
| 503, "the source of the credential for this role is away" | The gateway's log has the Connection and the reason, such as a Secret that isn't there |
| 503, "somebody has to approve" | A plugin waits for a person. The answer says where to approve it, if the plugin does |

[When something fails](/access-proxy/gateway#when-something-fails) has the answers that both kinds of gateway give.
