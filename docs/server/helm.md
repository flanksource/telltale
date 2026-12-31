---
description: Install the Telltale server on Kubernetes with one Helm chart, with an access broker or a vault if you want them, and set those up from the browser.
---

# Install with Helm

The chart `telltale` always installs the server. The other parts are off until you turn them on:

| Part | Turn on | What you get |
| --- | --- | --- |
| [Server](#server) | Always there | `telltale serve`: OpenTelemetry traces and profiles, a hub for agents, and the API |
| [Access broker](#access-broker) | `accessBroker.enabled` | The operator, its resource types, and a broker |
| [Access gateway](#access-gateway) | `accessGateway.enabled` | Gateways for a broker of another namespace |
| [Vault](#vault) | `vault.enabled` | The ledger of an organization, and a vault in a pod or an observer if you want them |
| [Vault hub](#vault-hub) | `vaultHub.enabled` | A hub that organizations with a vault connect to |

You need Kubernetes 1.27 or later, or 1.30 for an access gateway, nodes with `linux/amd64`, a storage class and Helm 3.14 or later. The chart comes with each release after v0.0.52, with the same number without the `v`. Until then, use the folder `chart` of the source in place of the address below.

Give an access broker, an access gateway and a vault a namespace and a release of its own, which then has a server of its own too. The broker needs that: whoever can change things in its namespace can give themselves any role.

```sh
helm show values oci://ghcr.io/flanksource/charts/telltale --version "$VERSION"
```

That prints every setting with what it means. A setting that the chart doesn't know is refused, so a typing error can't go unnoticed.

## Server

```sh
helm install telltale oci://ghcr.io/flanksource/charts/telltale --version "$VERSION" \
  --namespace telltale --create-namespace
```

The most used settings:

| Setting | Default | Meaning |
| --- | --- | --- |
| `server.otlp.enabled` | `true` | Receive OpenTelemetry on ports 4317 (gRPC) and 8080 (HTTP) |
| `server.otlp.retention` | `720h` | How long received telemetry is kept |
| `server.recordings.maxAge`, `maxSize` | `168h`, 10 GiB | When finished recordings are removed |
| `server.persistence.size`, `storageClass` | `20Gi` | The volume. Recordings and telemetry have to fit on it together |
| `server.ingress` | Off | An Ingress. It needs `host` and `tlsSecret` |
| `server.resources` | 1 GiB of memory at most | |
| `server.extraArgs`, `extraEnv`, `extraEnvFrom` | | Anything else that [`telltale serve`](/reference/cli) takes |

Then [make tokens](/server/kubernetes#make-tokens), [connect agents](/server/kubernetes#connect-agents) and [send traces](/server/kubernetes#send-opentelemetry-traces). With the release name `telltale`, the Deployment and Service are `telltale-server`. The web page can't send a token, so an Ingress alone [isn't enough for browsers](/server/kubernetes#use-the-web-workspace).

## Set up from the browser

The web page of the server can set up an access broker, and the ledger of a vault. You enter what they need, see what would be made, and agree to it. The signing key of the broker and the seed of the ledger are made in the cluster, and no page shows them.

Turn on setup, and the part that you want:

```sh
helm install telltale oci://ghcr.io/flanksource/charts/telltale --version "$VERSION" \
  --namespace telltale-access --create-namespace \
  --set setup.enabled=true \
  --set accessBroker.enabled=true --set accessBroker.broker.enabled=false
```

`accessBroker.broker.enabled=false` leaves the broker to setup. For a ledger, use `--set vault.enabled=true` and leave out `vault.network`: its pod then waits for what setup makes, and starts by itself.

The server prints a code when it starts. Read it, open the page through a port-forward, and enter it:

```sh
kubectl logs -n telltale-access deploy/telltale-server -c setup | grep "Setup code" | tail -n 1
kubectl port-forward -n telltale-access svc/telltale-server 8080:8080
```

Then go to `http://localhost:8080/setup`. The code works once and for an hour, and after five wrong ones it doesn't work any more. Your session is over after an hour too. The page can then have the server print a new code into its log, at most once a minute, which ends the last one.

**Whoever has the code can make a broker of which they are the administrator**, and so give themselves every role that your clouds and clusters trust it with. Everybody who can read the log of the pod can get one. A token of the server's API is not enough: setup has a sign-in of its own, which opens nothing else of the server.

While setup is on, a container of its own beside the server can do this in the namespace of the release, and nothing elsewhere:

| It can | It can't |
| --- | --- |
| Make Secrets, ConfigMaps and AccessBrokers | Read, change or remove a Secret or a ConfigMap |
| Read AccessBrokers, and the Deployments of the operator and the ledger | Change or remove an AccessBroker |

**The seed of a ledger for production is encrypted by a key** in AWS KMS or Google Cloud KMS. The page takes the ID of one, or makes one after it showed you what that takes. For both, setup needs an identity in that cloud: name it in `setup.serviceAccount.annotations`, and the ledger's in `vault.ledger.serviceAccount.annotations`. If setup may not make keys, the page gives you [the command](/vault#keys-for-services-and-jobs) to run yourself.

- **Amazon EKS** gives the identity only to setup's container.
- **Google Kubernetes Engine** gives it to the whole pod, so whoever has a token of the server's API could use it too. Make the key with the command instead, and let setup only use that one key.

Setup never overwrites. If there is something by a name already, it says so and makes nothing. If the second of two objects can't be made, it says what is there and how to remove it.

Only that container has the token for these rights. The server passes on what the page sends, and has no rights in the cluster itself. So neither has anybody with a token of its API.

**Turn setup off when you are done.** That takes the rights away, and leaves what was made:

```sh
helm upgrade telltale oci://ghcr.io/flanksource/charts/telltale --version "$VERSION" \
  --namespace telltale-access --reset-then-reuse-values --set setup.enabled=false
```

## Access broker

To set one up without the browser, make the Secret with the signing key and the client secret [first](/access-proxy/broker#what-every-broker-needs), in the namespace of the release. The chart never takes a secret as a setting, because Helm keeps settings in the cluster.

Save this as `broker-values.yaml`. `spec` is that of an [AccessBroker](/reference/resources/accessbroker):

```yaml
accessBroker:
  enabled: true
  broker:
    spec:
      address: https://access.example.com
      signIn:
        name: google
        issuer: https://accounts.google.com
        clientID: 1234.apps.googleusercontent.com
        clientSecret: GOOGLE_CLIENT_SECRET
        require: {hd: example.com}
      administrators:
        - {provider: google, claims: {email: ada@example.com}}
      secretName: telltale-access
      route: {gatewayClassName: envoy}
```

```sh
helm install telltale oci://ghcr.io/flanksource/charts/telltale --version "$VERSION" \
  --namespace telltale-access -f broker-values.yaml
kubectl get accessbrokers -n telltale-access
```

- **Policies** can be settings too: `accessBroker.accessPolicies` and `accessBroker.vaultPolicies` have the `spec` of each by its name. Or apply them yourself.
- `accessBroker.broker.githubAppSecrets` grants the broker `get` on only the listed [GitHub App Secrets](/access-proxy/broker-kubernetes#sign-with-a-kubernetes-secret) in the release namespace. The default is `[]`. Supply names only, never PEM data.
- **`accessBroker.broker.enabled: false`** installs the operator alone.
- **`accessBroker.operator.namespaces`** has it look after more namespaces, such as those of [access gateways](#access-gateway). They have to be there already.
- **`connections.installCRD: true`** makes the resource type `Connection` for a cluster without Mission Control. You need it for `clusters` in the broker, and for access gateways.
- **`accessBroker.operator.allNamespaces: true`** has it look after the brokers and gateways of every namespace. It can then run pods in all of them, so whoever controls it controls the cluster.
- **`accessBroker.operator.enabled: false`** makes only the broker and policies, for an operator that is there already.

### Upgrade the resource types

Helm installs the resource types once, and never changes them. Before an upgrade, apply those of the new release:

```sh
helm show crds oci://ghcr.io/flanksource/charts/telltale --version "$VERSION" | kubectl apply --server-side --force-conflicts -f -
```

If you remove the release with `helm uninstall`, the broker goes with it. The resource types, and the volume with the record of the grants, stay.

## Access gateway

An [access gateway](/access-proxy/gateway-kubernetes) holds the credentials for roles with the access `remote-proxy`. It gets a release and a namespace of its own, apart from the broker's.

Make the namespace, and have the broker's release look after it and accept the gateway. Add this to `broker-values.yaml`:

```yaml
connections:
  # Leave this out if the cluster has Mission Control.
  installCRD: true
accessBroker:
  operator:
    namespaces: [ai-gateway]
  broker:
    spec:
      accessGateway: https://ai.example.com
      accessGatewayNamespace: ai-gateway
```

```sh
kubectl create namespace ai-gateway
helm upgrade telltale oci://ghcr.io/flanksource/charts/telltale --version "$VERSION" \
  --namespace telltale-access -f broker-values.yaml
```

The broker's release was installed before gateways were there? Then [update the resource types](#upgrade-the-resource-types) first.

Save this as `gateway-values.yaml`. Each gateway has the `spec` of an [AccessGateway](/reference/resources/accessgateway) by its name. A broker from this chart is called `telltale-access`:

```yaml
accessGateway:
  enabled: true
  gateways:
    ai:
      address: https://ai.example.com
      brokerRef: {name: telltale-access, namespace: telltale-access}
      connections:
        - matchLabels: {gateway: ai}
      kubernetes:
        route: {gatewayClassName: envoy}
```

```sh
helm install telltale oci://ghcr.io/flanksource/charts/telltale --version "$VERSION" \
  --namespace ai-gateway -f gateway-values.yaml
kubectl get accessgateways -n ai-gateway
```

Then [add its connections](/access-proxy/gateway-kubernetes#3-add-the-connections). The chart takes no credentials as settings.

## Vault

This runs the services of a [vault](/vault) that need no special machine: an organization's ledger, an observer, and a vault in a pod. **A vault in a pod is weaker than one on AWS**: whoever administers the cluster, its nodes or its volumes could use its shares. For one that proves which machine and release it runs on, use `telltale vault aws init`.

Run `telltale vault init` on your own computer first. It makes `network.yaml` and the ledger's seed. Then:

```sh
kubectl create namespace telltale-vault
kubectl create secret generic ledger-seed -n telltale-vault --from-file=ledger.seed
helm install telltale oci://ghcr.io/flanksource/charts/telltale --version "$VERSION" \
  --namespace telltale-vault \
  --set vault.enabled=true \
  --set-file vault.network=network.yaml \
  --set vault.ledger.organization=acme \
  --set vault.ledger.seedSecret=ledger-seed \
  --set vault.ledger.ingress.enabled=true \
  --set vault.ledger.ingress.host=ledger.example.com \
  --set vault.ledger.ingress.tlsSecret=ledger-tls
```

**A production network needs the seed encrypted.** Make a [key for storage](/vault#keys-for-services-and-jobs) that the ledger may use, encrypt the seed with `telltale vault seal`, and make the Secret of that with `--from-file=ledger.seed=ledger.sealed`. Then say which key it is, and which identity the ledger has in the cloud:

```yaml
vault:
  ledger:
    seedKey:
      awsKMS: {keyID: "arn:aws:kms:eu-west-1:123456789012:key/…", region: eu-west-1}
    serviceAccount:
      annotations: {eks.amazonaws.com/role-arn: "arn:aws:iam::123456789012:role/telltale-ledger"}
```

With Google Cloud, use `gcpKMS: {keyID: projects/…}` and the annotation `iam.gke.io/gcp-service-account`. `vault.pod` and `vault.observer` have the same `serviceAccount.annotations`.

The address in `network.yaml` has to lead to this ledger, for every organization. A production network needs `https`: use the Ingress as above, or have the ledger answer with a certificate itself with `vault.ledger.tlsSecret`.

To add a vault in a pod, turn on `vault.pod.enabled`, and set `vault.pod.name` and `vault.pod.url`. In a production network it also needs `vault.pod.key` to sign with, and `vault.pod.storage` to encrypt what is on its volume. [Run a vault in a pod](/vault#run-a-vault-in-a-pod) has the steps from there to a secret in it.

To add an observer, [enrol it](/vault#set-up-an-organization), and make a Secret with its `member.json`. Its key is in a cloud too:

```yaml
vault:
  observer:
    enabled: true
    name: acme/watcher
    secret: watcher
    key:
      awsKMS: {keyID: "arn:aws:kms:eu-west-1:123456789012:key/…", region: eu-west-1}
```

`vault.ledger.enabled: false` leaves the ledger out, such as to run an observer elsewhere.

**Back up the ledger's volume.** Its entries are nowhere else.

## Vault hub

A [hub](/vault#use-a-hub) introduces devices to a vault, passes drafts on and tells people what waits. It can read the ledgers of the organizations that connect, and approve nothing. Whoever runs one needs no vault, so give it a namespace and a release of its own.

It needs a key in a cloud's key service, which protects what it keeps, and the genesis of each organization that may connect. An administrator of the organization gets that from `telltale vault hub well-known`, also before there is a hub. Save this as `hub-values.yaml`:

```yaml
vaultHub:
  enabled: true
  organizations: [<genesis of acme>]
  key:
    gcpKMS: {keyID: projects/acme/locations/europe-west1/keyRings/hub/cryptoKeys/hub}
  serviceAccount:
    annotations: {iam.gke.io/gcp-service-account: hub@acme.iam.gserviceaccount.com}
  ingress:
    enabled: true
    host: hub.example.com
    tlsSecret: hub-tls
```

```sh
helm install telltale oci://ghcr.io/flanksource/charts/telltale --version "$VERSION" \
  --namespace telltale-hub --create-namespace -f hub-values.yaml
```

The administrators can then [connect their organization](/vault#connect-your-organization). To add another one, add its genesis and run `helm upgrade`. That restarts the hub, which ends invites that are open, and nothing else.

**To push to the vault app,** the hub needs a key for Apple's push service. Make a Secret with it, and name it with the IDs of the key and of your team:

```sh
kubectl create secret generic apns -n telltale-hub --from-file=AuthKey.p8
```

```yaml
vaultHub:
  apns: {secret: apns, keyID: ABC123DEFG, teamID: TEAM123456}
```

Without one, the hub sends only to webhooks. The hub reaches only `https` addresses of the internet. If your ledgers are on a private network, and the hub is yours alone, set `vaultHub.privateAddresses`.

### Have the hub run ledgers

A hub can run the ledgers too, so that nobody needs a server for one. With sign-up, it has a page where anybody can start a vault with an iPhone:

```yaml
vaultHub:
  hosting:
    enabled: true
    url: https://hub.example.com
  accounts:
    signUp: true
    issuer: https://clerk.example.com
    publishableKey: pk_live_…
```

- **`url` is for good.** Ledgers are under it, and their members know them by that address.
- **`organizations` can be empty then.** Others who run their own ledger still need to be in it.
- **For sign-up you need an app at [Clerk](https://clerk.com)**, which says who somebody is and nothing else. The hub takes its address and its publishable key. Never give it the secret key. If that app requires an organization of everybody, also turn on **Create first organization automatically** there. Otherwise Clerk asks each new person to make one. The hub doesn't use these organizations: a vault belongs to the person who started it.
- **To let people install the iPhone app from the page**, set `accounts.app.testFlight` to its public link. For a development build, set `accounts.app.url` to its `.ipa` file and `accounts.app.version` to its version. Apple lets that run only on iPhones that you registered. The page has a QR code for either, and offers TestFlight first.
- **Ledgers are only for tests**, unless you set `hosting.production`.
- **`hosting.total` limits how many ledgers there are**, 50 by default. All of them are in memory, so raise `resources.limits.memory` with it. Everything else that has a limit is in the chart's `values.yaml`.

**The hub can read the ledgers that it runs, and could leave entries out.** It can't add one that needs a signature of yours, or open a secret. [Witnesses](/vault#have-vaults-witness-the-ledgers) see whether it shows everybody the same.

**Back up the hub's volume.** The entries of these ledgers are nowhere else.

### Keep what the hub has

**Keep the volume and the key.** The hub's own keys are on that volume, encrypted. Without either, every organization has to enrol the hub again.

## Upgrade and remove

Each part runs one pod, and is away for some seconds during an upgrade. Two at once would damage what they store.

`helm uninstall` leaves the volumes, and an install with the same name and namespace uses them again. To delete one for good, with everything on it, run `kubectl delete pvc <name>`. Set `persistence.keep` to `false` for a volume that should go with the release.
