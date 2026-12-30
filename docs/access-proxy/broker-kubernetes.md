---
description: Run an access broker on Kubernetes, with the operator and an AccessBroker resource or as a Deployment of your own.
---

# Run a broker on Kubernetes

This guide runs an access broker in a cluster. An operator can make and look after everything that it needs, or you can deploy `telltale access serve` yourself. Read [Run a broker](/access-proxy/broker) first for what a broker is and who should run it.

The [Helm chart](/server/helm#access-broker) installs the operator and a broker together, in place of steps 1, 2 and 4 below.

You need:

- A cluster with `linux/amd64` nodes, which the image `ghcr.io/flanksource/telltale` is built for, and a storage class for a volume of 1 GiB.
- An `https` address that people, workloads and every upstream can reach, with a certificate that they trust. A port forward isn't enough: the broker refuses an `http` address, and clouds have to read its keys.
- A [signing key](/access-proxy/broker#what-every-broker-needs) and, for people only, a sign-in client.
- `kubectl`, with the rights to create a namespace and CustomResourceDefinitions.

:::warning
Give the broker a namespace of its own. Whoever can change the resources below, read its Secret or run a pod with its service account can give themselves any role. Let only your deployment tool change them, and keep other Secrets out of the namespace.
:::

## Use the operator

`telltale access operator` runs a broker for each `AccessBroker` resource. It makes the Deployment, volume, service account, role and Service, and also a Gateway and an HTTPRoute if you want them. It needs a release newer than v0.0.49.

### 1. Install the resource types

Set `VERSION` to your release:

```sh
for name in accessbrokers accessgateways accesspolicies vaultpolicies; do
  kubectl apply -f "https://raw.githubusercontent.com/flanksource/telltale/$VERSION/crds/telltale.flanksource.com_$name.yaml"
done
```

### 2. Install the operator

Save this as `operator.yaml`. Put your release in place of `REPLACE`, in both places:

```yaml file="../../examples/access-operator/operator.yaml"
```

```sh
kubectl apply -f operator.yaml
kubectl rollout status deployment/telltale-access-operator -n telltale-access
```

This looks after the broker in `telltale-access`, and an [access gateway](/access-proxy/gateway-kubernetes) in `ai-gateway`. If you need no gateway, leave out that namespace, its RoleBinding, and the flags `--namespace=ai-gateway`, `--gateway-role` and `--gateway-policies-role`. To look after all namespaces, leave out `--namespace`, and bind the operator's ClusterRole with a ClusterRoleBinding.

### 3. Store the secrets

The Secret needs `SIGNING_KEY`. Include the client secret only when you configure `signIn`:

```sh
kubectl create secret generic telltale-access -n telltale-access \
  --from-file=SIGNING_KEY=signing-key.pem \
  --from-file=GOOGLE_CLIENT_SECRET=client-secret.txt
```

If you keep the Secret in Git, `telltale` can [make both and encrypt them with SOPS](/access-proxy/broker#prepare-a-sops-file). Your deployment tool has to decrypt the file, or you apply it yourself:

```sh
sops decrypt secrets.enc.yaml | kubectl apply -f -
```

### 4. Describe the broker

Set `address`, `administrators` and `secretName`, plus `signIn` for people, `issuers` for workloads, or both. For workloads alone, omit `signIn` and `googleGroups`, list at least one trusted issuer with the broker address as its audience, and set `callers: workloads` in the AccessPolicy. Match the issuer name and service-account subject in `principals`.

```yaml file="../../examples/access-operator/broker.yaml"
```

| Field | Contents |
| --- | --- |
| `address` | The `https` address of the broker, without a path |
| `signIn` | Who people sign in with. `clientSecret` is the name of a key in the Secret, and not the secret. `require` says whose people |
| `administrators` | Who can [see and end everybody's grants](/access-proxy/broker#see-and-end-what-people-have) |
| `secretName` | The Secret from step 3 |
| `issuers` | [Who signs the tokens of workloads](/access-proxy/broker#say-who-signs-for-workloads) |
| `clusters` | Needed by `kubernetes` roles: which [Connections](#say-where-clusters-are) of this namespace say where a cluster is |
| `gcpProvider` | Needed by `gcp.serviceAccount` roles: the [provider that trusts the broker](/access-proxy/gcp#trust-the-broker) |
| `googleGroups` | Needed by policies that name Google groups: [how to look them up](/access-proxy/gcp#look-up-peoples-groups) |
| `accessGateway` | Needed by roles with `remote-proxy`: the address of the [access gateway](/access-proxy/gateway) |
| `accessGatewayNamespace` | The namespace of that gateway, if the [operator runs it](/access-proxy/gateway-kubernetes) |
| `storage` | `size` of the volume, 1Gi by default, and its `className` |
| `serviceAccount.annotations` | What makes the service account one of a cloud, for a [key in Cloud KMS](#use-a-github-app). It has the name of the resource |
| `route` | Makes a Gateway and an HTTPRoute |

The [AccessBroker reference](/reference/resources/accessbroker) has every field.

**With `route`**, the cluster needs the [Gateway API](https://gateway-api.sigs.k8s.io) and a controller for the `gatewayClassName`. The certificate comes from the Secret `<name>-tls`. If cert-manager looks after Gateways in your cluster, an annotation such as the one in the example has it make that Secret. Otherwise make it yourself. Then point the DNS name of `address` at the Gateway.

**Without `route`**, send HTTPS traffic for the address to the Service, which has the name of the resource and listens on port 8080 without TLS.

```sh
kubectl apply -f broker.yaml
kubectl get accessbrokers -n telltale-access
curl https://access.example.com/health
```

`Ready` is `True` once the broker runs. The column `Reason` says why not.

#### Say where clusters are

`clusters` picks `Connection` resources of the type `kubernetes` in the broker's namespace, in the same way as an [access gateway](/access-proxy/gateway-kubernetes#4-describe-the-gateway) picks its own. A role names a cluster by the name of its Connection:

```yaml
apiVersion: mission-control.flanksource.com/v1
kind: Connection
metadata:
  name: staging
  namespace: telltale-access
  labels: {access: clusters}
spec:
  kubernetes:
    certificate:
      value: |
        apiVersion: v1
        kind: Config
        clusters:
          - name: staging
            cluster:
              server: https://staging.example.com:6443
              certificate-authority-data: LS0t...
        contexts:
          - {name: staging, context: {cluster: staging}}
        current-context: staging
```

Only the server and its certificate authority count. The kubeconfig can also come from a ConfigMap. One with a user's credential is refused, and so is one from a Secret: the broker signs its own tokens for the cluster and needs neither.

`Connection` comes with Mission Control. Without it, the [Helm chart](/server/helm) makes the resource type with `connections.installCRD=true`.

:::note
`clusters` was a map of names to `server` and `ca` in earlier releases. Turn each entry into a Connection as above, before you upgrade the operator.
:::

### 5. Add a policy

Apply [policies](/access-policies) into the same namespace. The broker takes up a change at once. So does an access gateway on Kubernetes. One on Cloudflare doesn't: [deploy it again](/access-proxy/gateway#look-after-it) after every change.

```sh
telltale access policies validate policies.yaml
kubectl apply -n telltale-access -f policies.yaml
kubectl get accesspolicies -n telltale-access
```

A policy that doesn't hold grants nothing until you fix it, and its `Reason` says what is wrong. The others go on. Where two policies have a role of the same name, the older one keeps it. That also holds for two `VaultPolicy` resources with the same secret.

If you configured `signIn`, sign in:

```sh
telltale access login --broker https://access.example.com
telltale access list
```

## What the status says

An `AccessBroker` has one condition, `Ready`. To see its reason, run `kubectl get accessbroker telltale-access -n telltale-access -o jsonpath='{.status.conditions[0]}'`.

| Reason | Meaning | What to do |
| --- | --- | --- |
| `Running` | The broker answers | |
| `Starting` | Its pod isn't ready yet. It waits for the volume, the Secret, or the first good answer of `/health` | Wait. If it lasts, look at the events of the pod |
| `NotStarting` | The Deployment gave up waiting | Read `kubectl logs` and the events of the pod. A Secret or a key in it may be missing, or the sign-in provider out of reach |
| `Refused` | The resource doesn't hold. Nothing was changed, and a broker that runs goes on with the settings that it had | Fix what the message names |
| `Failed` | The cluster refused something, or there is an object of that name that the operator didn't make | Read the message, which names the kind |

The condition on an `AccessPolicy` or `VaultPolicy` comes from the broker: `InUse`, or `Refused` with what is wrong.

## What the operator doesn't do

- **It can't read Secrets.** So it can't tell you that a key is missing. Whoever can change an `AccessBroker` decides who its administrators are and which Secret of the namespace it mounts, so protect it as you do the policies.
- **It doesn't restart the broker when a Secret changes.** Run `kubectl rollout restart deployment/<name>` after you change `SIGNING_KEY`. A new client secret is taken up without that.
- **It doesn't delete the volume.** If you delete the `AccessBroker`, everything goes but the PersistentVolumeClaim, with the record of the grants on it. A broker that you make again by the same name uses it. Delete the claim yourself if you are sure.
- **It doesn't take over objects that it didn't make.** Choose another name, or remove them.
- **It runs one replica**, since one process at a time may use the database. The broker is away for some seconds when its settings or image change. There are no fields for its resources or where it runs.
- **It keeps its objects as they should be.** It undoes changes that you make to them by hand.
- **It makes no backup**, no DNS name and no certificate.

## Deploy it yourself

`telltale access serve` is the broker as a server of its own, which the operator runs too. Use it directly if you can't run an operator. It needs v0.0.45 or later.

Apply the CustomResourceDefinitions first, which the command line prints too:

```sh
telltale access policies crd | kubectl apply -f -
telltale vault policy crd | kubectl apply -f -
```

Create the namespace and the Secret as above. Then save this as `broker.yaml`, with your release and settings:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata: {name: telltale-access, namespace: telltale-access}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: telltale-access, namespace: telltale-access}
rules:
  - apiGroups: [telltale.flanksource.com]
    resources: [accesspolicies, vaultpolicies]
    verbs: [get, list, watch]
  - apiGroups: [telltale.flanksource.com]
    resources: [accesspolicies/status, vaultpolicies/status]
    verbs: [update]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: telltale-access, namespace: telltale-access}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: telltale-access}
subjects:
  - {kind: ServiceAccount, name: telltale-access, namespace: telltale-access}
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: telltale-access, namespace: telltale-access}
spec:
  accessModes: [ReadWriteOnce]
  resources: {requests: {storage: 1Gi}}
---
apiVersion: v1
kind: Service
metadata: {name: telltale-access, namespace: telltale-access}
spec:
  selector: {app.kubernetes.io/name: telltale-access}
  ports:
    - {name: http, port: 8080, targetPort: http}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: telltale-access, namespace: telltale-access}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector:
    matchLabels: {app.kubernetes.io/name: telltale-access}
  template:
    metadata:
      labels: {app.kubernetes.io/name: telltale-access}
    spec:
      serviceAccountName: telltale-access
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile: {type: RuntimeDefault}
      containers:
        - name: broker
          image: ghcr.io/flanksource/telltale:REPLACE
          args: [access, serve]
          env:
            - name: SIGN_IN
              value: |
                {"address": "https://access.example.com",
                 "provider": {"name": "google", "issuer": "https://accounts.google.com",
                   "client_id": "1234.apps.googleusercontent.com",
                   "secret": "GOOGLE_CLIENT_SECRET", "require": {"hd": "example.com"}}}
            - name: ADMINISTRATORS
              value: '[{"provider": "google", "claims": {"email": "ada@example.com"}}]'
          ports:
            - {name: http, containerPort: 8080}
          startupProbe:
            httpGet: {path: /health, port: http}
            periodSeconds: 5
            timeoutSeconds: 10
            failureThreshold: 60
          readinessProbe:
            tcpSocket: {port: http}
          livenessProbe:
            tcpSocket: {port: http}
          resources:
            requests: {cpu: 10m, memory: 128Mi}
            limits: {memory: 512Mi}
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: [ALL]}
          volumeMounts:
            - {name: data, mountPath: /data}
            - {name: secrets, mountPath: /secrets, readOnly: true}
      volumes:
        - name: data
          persistentVolumeClaim: {claimName: telltale-access}
        - name: secrets
          secret: {secretName: telltale-access, defaultMode: 0440}
```

For workloads alone, replace `SIGN_IN` with `BROKER_ADDRESS` (the HTTPS address) and `ISSUERS` (a nonempty JSON array). End TLS for the broker address in front of the Service and let requests take up to a minute.

- **Run one replica, with the strategy `Recreate`.** Only one process at a time may use the SQLite file.
- **`/health` is for the startup probe alone.** It checks the sign-in provider only if configured.
- **Settings are environment variables.** `ISSUERS`, `GCP_PROVIDER`, `GOOGLE_GROUPS` and `GATEWAY` have the same contents as [on Cloudflare](/access-proxy/broker-cloudflare#settings). `GITHUB_APPS` is refused here: [use a VaultPolicy](#use-a-github-app). `CLUSTER_CONNECTIONS` has the list from `clusters` above as JSON, and needs the rights of the role `telltale-access-broker-clusters` in the operator's example.
- **Broker signing and sign-in secrets are files**, one for each key of the mounted Secret. References to 1Password don't work here.
- Transforms need nothing more. The broker evaluates them itself.

| Flag | Default | Meaning |
| --- | --- | --- |
| `--listen` | `:8080` | Address to listen on |
| `--database` | `/data/access.db` | The SQLite file. The broker makes it, and its tables, if they aren't there |
| `--secrets` | `/secrets` | Directory with a file for each secret |
| `--namespace` | The one that it runs in | Namespace of the policies |

## Use a GitHub App

A `VaultPolicy` in the broker's namespace names the App, its key and the repositories and permissions a role can request. Choose exactly one source per key. With Google Cloud Key Management Service (KMS), the broker requests each signature and never sees the private key:

```yaml file="../../examples/vault/github-app-in-kms.yaml"
```

### Sign with a Kubernetes Secret

For local or self-hosted use, the broker can sign GitHub App JWTs itself. **The broker receives the raw private key.** Anyone who compromises it can copy the key and use the App outside the policy's limits. Use a dedicated Secret per App because Kubernetes grants access to the whole Secret. Prefer KMS when the key must stay outside the broker.

Create the Secret in the broker namespace from the RSA PEM that GitHub generated:

```sh
kubectl -n telltale-access create secret generic runner-app-key --from-file=app.pem=./github-app.pem
```

On upgrade, apply the updated `VaultPolicy` CRD first. In the example above, replace `spec.keys` with the following and set the App and installation IDs, permissions and repository rule for your installation:

```yaml
keys:
  - secret: build-runners
    valueFrom:
      secretKeyRef: {name: runner-app-key, key: app.pem}
```

With Helm, set `accessBroker.broker.githubAppSecrets: [runner-app-key]` in the release values. Otherwise grant only `get` on that name to the broker's service account, which the operator names after the `AccessBroker`:

```sh
kubectl -n telltale-access create role runner-app-reader --verb=get --resource=secrets --resource-name=runner-app-key
kubectl -n telltale-access create rolebinding runner-app-reader --role=runner-app-reader --serviceaccount=telltale-access:telltale-access
```

Set `github.app.credential: build-runners` on the role. For gavel-proxy, keep the existing workload OIDC exchange with `issuers`, `callers: workloads` and `access: [install]`. The broker still needs its own `SIGNING_KEY`, but no human sign-in, Vault service or Google credentials. It reads the selected Secret on each new signature, so rotation needs no restart. An unreadable Secret, missing entry or invalid PEM stops issuance without trying KMS. Policy readiness alone doesn't check the Secret.

### Make the App with a command

`telltale access github-app create` makes the App, moves its key into a hardware security module (HSM) of Cloud KMS, and prints the `VaultPolicy`. The key is never on a disk, and nobody can read it from KMS again. The command needs v0.0.48 or later. You need:

- To be an owner of the GitHub organization.
- A Google Cloud project with the Cloud KMS API, and the roles `roles/cloudkms.admin` and `roles/cloudkms.signerVerifier` for yourself. The command signs with the key once it is there, to see whether it works.
- To be signed in with `gcloud auth application-default login`.

In a terminal, it asks for what it needs, shows what it would do, and changes nothing until you agree. The policy goes into the file:

```sh
telltale access github-app create > acme-runners.yaml
kubectl apply -f acme-runners.yaml
```

At the end it prints the same command with its flags. In a script, see what it would do first. This reads the key from Cloud KMS, if there is one, and changes nothing:

```sh
telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
  --repository storefront --permission administration=write --permission metadata=read \
  --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale-access \
  --signer serviceAccount:broker@acme-prod.iam.gserviceaccount.com --namespace telltale-access
```

Then run it again with `--apply`, and keep the policy that it prints:

```sh
telltale access github-app create --organization acme --name acme-runners --homepage https://acme.example.com \
  --repository storefront --permission administration=write --permission metadata=read \
  --key-ring projects/acme-prod/locations/europe-west1/keyRings/telltale-access \
  --signer serviceAccount:broker@acme-prod.iam.gserviceaccount.com --namespace telltale-access \
  --apply > acme-runners.yaml
kubectl apply -f acme-runners.yaml
```

1. It makes the key ring and the key if they aren't there, lets `--signer` sign with the key, and makes an import job, which ends after three days. **A key ring and a key can never be deleted**, so choose their names with care.
2. Your browser opens GitHub, where you confirm the App.
3. It imports the App's key.
4. Your browser opens GitHub again, where you install the App. Choose **Only select repositories**, and exactly the ones that you gave. The command waits until that is so, and says what to change.

`--signer` is the Google service account of the broker, which `serviceAccount.annotations` with `iam.gke.io/gcp-service-account` gives it on Google Kubernetes Engine. Roles name the App in `github.app.credential` by `--secret`, or by `--name` without it. That is the name of the key in KMS too.

| What goes wrong | What to do |
| --- | --- |
| The App is there without a key that works | Delete the App at the address that the command prints, and start again. The key in KMS can stay: a new App's key becomes a new version of it |
| The App is there with its key, and isn't installed yet | It prints no policy. Delete the App and start again, or install it yourself and write the policy like the example above, with the App ID and key version that the command printed |
| The key in KMS isn't one in an HSM that signs and is for imported keys only | Give another name with `--secret` |
| The key is lost later | GitHub can generate another for the same App, but not into KMS. Delete the App and make it again |

### Make the App by hand

1. Create the App and install it on its repositories, as in the [GitHub guide](/access-proxy/github#trust-the-broker).
2. Import its private key into a KMS key for signing, of the type RSA 2048 with PKCS #1 padding and SHA-256.
3. Let the broker's Google service account sign with it. That is the permission `cloudkms.cryptoKeyVersions.useToSign`, which the role `roles/cloudkms.signer` has. On Google Kubernetes Engine, `serviceAccount.annotations` with `iam.gke.io/gcp-service-account` makes the broker that account.
4. Apply the policy, and look at `kubectl get vaultpolicies`.

A role then names the secret as its `github.app.credential`. See [Keep a key in a cloud key service](/vault#keep-a-key-in-a-cloud-key-service).

## Read the record

The record is in the SQLite file `access.db` on the volume. The broker's image has no shell and no SQLite, so read the file with a pod of your own, from an image that has `sqlite3`. Put its name in place of `SQLITE_IMAGE`:

```yaml
apiVersion: v1
kind: Pod
metadata: {name: read-record, namespace: telltale-access}
spec:
  restartPolicy: Never
  # The volume can be on one node at a time: that of the broker.
  affinity:
    podAffinity:
      requiredDuringSchedulingIgnoredDuringExecution:
        - topologyKey: kubernetes.io/hostname
          labelSelector:
            matchLabels: {app.kubernetes.io/instance: telltale-access}
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    runAsGroup: 65532
    fsGroup: 65532
    seccompProfile: {type: RuntimeDefault}
  containers:
    - name: sqlite
      image: SQLITE_IMAGE
      command:
        - sqlite3
        - /data/access.db
        - >-
          SELECT datetime(e.at, 'unixepoch'), e.event, e.subject, g.role, g.reason
          FROM access_events e JOIN access_grants g ON g.id = e.grant_id ORDER BY e.id;
      securityContext:
        allowPrivilegeEscalation: false
        capabilities: {drop: [ALL]}
      volumeMounts:
        - {name: data, mountPath: /data}
  volumes:
    - name: data
      persistentVolumeClaim: {claimName: telltale-access}
```

```sh
kubectl apply -f read-record.yaml
kubectl logs read-record -n telltale-access
kubectl delete pod read-record -n telltale-access
```

The label is the one that the operator gives the broker of that name. If you deployed the broker yourself, use `app.kubernetes.io/name: telltale-access`. [Run a broker](/access-proxy/broker#read-the-record) describes the tables.

## Back it up

Take snapshots of the volume, with the CSI snapshots of your cluster or the ones of your cloud. A snapshot has to hold `access.db` and the files `access.db-wal` and `access.db-shm` beside it, all of the same moment. To copy only the database, use `VACUUM INTO` in `sqlite3` as above, and not a copy of the one file.

To restore, stop the broker, put the volume's content back, and start it. The operator starts it again by itself, so stop the operator first:

```sh
kubectl scale deployment/telltale-access-operator -n telltale-access --replicas=0
kubectl scale deployment/telltale-access -n telltale-access --replicas=0
```

Grants and sign-ins that were ended after the snapshot are back until their time is up. [End them again](/access-proxy/broker#see-and-end-what-people-have).

## Upgrade

1. Apply the CustomResourceDefinitions of the new release.
2. With the operator, put the new release into `operator.yaml` in both places and apply it. The brokers run the image in `--image`, so they are upgraded too. Without it, change the image of your Deployment.
3. Wait for `Ready`, and check `kubectl get accesspolicies`. A new release may refuse a policy that the last one took.

The broker adds new tables to its database as it starts.

To [replace the signing key](/access-proxy/broker#replace-the-signing-key), add `OTHER_SIGNING_KEY` to the same Secret, and restart the Deployment after each step. For a Secret in a SOPS file, `telltale access signing-key create --secret-file secrets.enc.yaml --secret-key OTHER_SIGNING_KEY` makes and adds it.

## Remove it

If you need the record, [copy it](#back-it-up) first, to somewhere outside the namespace.

**With the operator**, delete the broker. Its volume stays, with the record on it:

```sh
kubectl delete -f broker.yaml
```

Delete the access gateways too, if you have some, and wait until they are gone. Then delete the operator. This deletes the namespaces in the file too, and with them the Secrets, the policies and the volume:

```sh
kubectl delete -f operator.yaml
```

**If you deployed the broker yourself**, your `broker.yaml` has the PersistentVolumeClaim in it. So this deletes the volume and the record at once:

```sh
kubectl delete -f broker.yaml
```

Then delete the Secret, the policies and the namespace that you made for it.
