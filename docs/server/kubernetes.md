---
description: Run a Telltale server in a cluster, as a private one that you reach with a port-forward or as a hub for agents and exporters.
---

# Run on Kubernetes

This guide runs `telltale serve` in a cluster with plain manifests. The [Helm chart](/server/helm) does the same, and can also run an access broker or the ledger of a vault, and [set them up from the browser](/server/helm#set-up-from-the-browser). The result is a hub for the agents of your applications, and a receiver for their OpenTelemetry traces.

You may not need it. To record or inspect a Java application in a pod, `telltale jvm deploy` [reaches it from your own computer](/jvm-diagnostics-port#deployers). And the image has no shell and no `ps`, so a server in a pod can't record commands or show processes, neither its own nor those of the node.

You need:

- Nodes that run `linux/amd64`, the only platform of the image.
- A storage class for a volume.
- `kubectl`, with the right to create a namespace.

To run an access broker, use [its own guide](/access-proxy/broker-kubernetes) instead.

## Deploy it

Save this as `telltale.yaml`, with the release that you want:

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: telltale
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: telltale
  namespace: telltale
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests:
      storage: 20Gi
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: telltale
  namespace: telltale
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: telltale
  template:
    metadata:
      labels:
        app: telltale
    spec:
      automountServiceAccountToken: false
      nodeSelector:
        kubernetes.io/arch: amd64
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        runAsGroup: 65532
        fsGroup: 65532
        seccompProfile:
          type: RuntimeDefault
      terminationGracePeriodSeconds: 40
      containers:
        - name: telltale
          image: ghcr.io/flanksource/telltale:v0.0.47
          workingDir: /var/lib/telltale
          args:
            - serve
            - --host=0.0.0.0
            - --data-dir=/var/lib/telltale/data
            - --otlp
            - --otlp-grpc-listen=0.0.0.0:4317
            - --json-logs
          env:
            - name: XDG_CONFIG_HOME
              value: /var/lib/telltale/config
          ports:
            - name: http
              containerPort: 8080
            - name: otlp-grpc
              containerPort: 4317
          readinessProbe:
            httpGet:
              path: /health
              port: http
          livenessProbe:
            httpGet:
              path: /health
              port: http
            periodSeconds: 30
            failureThreshold: 4
          resources:
            requests:
              cpu: 100m
              memory: 256Mi
            limits:
              memory: 1Gi
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop: [ALL]
          volumeMounts:
            - name: state
              mountPath: /var/lib/telltale
            - name: tmp
              mountPath: /tmp
      volumes:
        - name: state
          persistentVolumeClaim:
            claimName: telltale
        - name: tmp
          emptyDir: {}
---
apiVersion: v1
kind: Service
metadata:
  name: telltale
  namespace: telltale
spec:
  selector:
    app: telltale
  ports:
    - name: http
      port: 8080
      targetPort: http
    - name: otlp-grpc
      port: 4317
      targetPort: otlp-grpc
```

- **One replica only.** The recordings are SQLite files, and one receiver at a time may write to a data directory. `Recreate` stops the old pod before the new one starts.
- **The volume holds both folders**, for recordings and for configuration. The server can't start if it can't write to the second one. `workingDir` is on it too, because connections that you add through the API are saved in `.connections` there.
- **`--host=0.0.0.0`** is needed because the default, `localhost`, can only be reached inside the pod. It also makes the API ask for a token.
- **The numbers under `resources` are a starting point.** Watch what your load uses.

Apply it, and wait until it is ready:

```sh
kubectl apply -f telltale.yaml
kubectl rollout status deployment/telltale -n telltale
```

## Make tokens

The image has no shell, but it has `telltale`. Each command prints its token once:

```sh
kubectl exec -n telltale deploy/telltale -- telltale agents token create ops --scope api
kubectl exec -n telltale deploy/telltale -- telltale agents token create checkout
```

The first one is for the API and for exporters. Whoever has it can read every recording, use the saved connections, and inspect each application that has an agent, or change it if its agent [allows that](/server/security#consent-to-changes). The second one only lets an agent connect. The hashes are on the volume, so tokens survive a restart. [Secure a server](/server/security#tokens) has the details.

Check the server through a port-forward:

```sh
kubectl port-forward -n telltale svc/telltale 8080:8080
curl -fsS -H "Authorization: Bearer $TELLTALE_API_TOKEN" http://localhost:8080/api/agents
```

### End a token

To end a token, delete its file. The image has no tools for that, so start a small pod that mounts the same volume. It has to run on the same node, because the volume is `ReadWriteOnce`. Save this as `token-files.yaml`:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: token-files
  namespace: telltale
spec:
  restartPolicy: Never
  automountServiceAccountToken: false
  affinity:
    podAffinity:
      requiredDuringSchedulingIgnoredDuringExecution:
        - labelSelector:
            matchLabels:
              app: telltale
          topologyKey: kubernetes.io/hostname
  securityContext:
    runAsNonRoot: true
    runAsUser: 65532
    runAsGroup: 65532
    fsGroup: 65532
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: shell
      image: busybox
      command: [sleep, "600"]
      workingDir: /state/config/telltale/agent-tokens
      securityContext:
        allowPrivilegeEscalation: false
        capabilities:
          drop: [ALL]
      volumeMounts:
        - name: state
          mountPath: /state
  volumes:
    - name: state
      persistentVolumeClaim:
        claimName: telltale
```

Find the file by the name that you gave the token, delete it, and remove the pod:

```sh
kubectl apply -f token-files.yaml
kubectl wait -n telltale --for=condition=Ready pod/token-files
kubectl exec -n telltale token-files -- grep -rl '"Name":"checkout"' .
kubectl exec -n telltale token-files -- rm ./<id>.json
kubectl delete -f token-files.yaml
```

If you still have the token, its ID is the part between `tt_` and the dot. The next request with it gets a 401. To disconnect an agent that used it, restart the server with `kubectl rollout restart -n telltale deployment/telltale`.

## Connect agents

Give a Go application that has the [SDK](/go-sdk) the address of the Service, and the agent token from a Secret in its own namespace:

```sh
kubectl create secret generic telltale-agent -n shop --from-literal=token="$AGENT_TOKEN"
```

```yaml
env:
  - name: TELLTALE_URL
    value: http://telltale.telltale.svc:8080
  - name: TELLTALE_TOKEN
    valueFrom:
      secretKeyRef:
        name: telltale-agent
        key: token
```

The agent connects by itself and appears under `GET /api/agents`. This address isn't encrypted, so use one with `https` if you don't trust the network between the pods.

## Send OpenTelemetry traces

Exporters need the API token, because an agent token can't write traces:

```yaml
env:
  - name: OTEL_EXPORTER_OTLP_TRACES_PROTOCOL
    value: grpc
  - name: OTEL_EXPORTER_OTLP_TRACES_ENDPOINT
    value: http://telltale.telltale.svc:4317
  - name: OTEL_EXPORTER_OTLP_TRACES_HEADERS
    value: Authorization=Bearer $(TELLTALE_API_TOKEN)
```

Set `TELLTALE_API_TOKEN` from a Secret, before the last entry. Since that token opens the whole API, with every recording and agent, it's better to give it to one OpenTelemetry Collector than to every application. See [Receive OpenTelemetry traces](/otlp-receiver#forward-from-an-opentelemetry-collector).

## Use the web workspace

The page can't send a token. Choose one of these:

- **For yourself:** run a second, private server. Take the manifest above without `--host`, `--otlp`, and `--otlp-grpc-listen`, the Service, and both probes, and give it another name. It listens on `localhost` in its pod, where `kubectl port-forward deploy/<name> 8080:8080` reaches it without a token. Agents can't connect to it.
- **For a team:** put a proxy in front that signs people in and adds the API token. See [people who use a browser](/server/security#encryption-and-people-who-use-a-browser).

Don't publish port 8080 through an Ingress by itself. Everybody who can reach it needs a token, but the port has no encryption.

## Set up a broker or a vault

With `--setup` among the `args`, the server prints a code, and its page `/setup` takes what an access broker or the ledger of a vault needs. **With the manifest above it makes nothing**, since the pod has no rights in the cluster. It shows the manifests without their secrets, for you to fill in and apply.

To have the server make them, use the [Helm chart](/server/helm#set-up-from-the-browser), which gives it the rights and says who can use them. Leave out `--setup` again when you are done.

## Upgrade and remove

Change the image's tag and apply the file again. The server is away for some seconds, and agents reconnect.

To remove it with every recording and token:

```sh
kubectl delete namespace telltale
```

## If the pod doesn't start

| You see | Cause |
| --- | --- |
| `exec format error` | The node isn't `linux/amd64` |
| `start telltale's own agent: agent directory: … permission denied` | The configuration folder isn't writable. Check `XDG_CONFIG_HOME`, the volume, and `fsGroup` |
| `otel/receiver.lock: record store is held by another process` | Another pod uses the same volume. Keep `replicas: 1` and `Recreate` |
| Only the help, and the pod restarts | `args` is missing |
| The probes fail | `--host` is missing, so only `localhost` in the pod answers |

[Troubleshooting](/troubleshooting) has more.
