---
description: Record the verb, resource, namespace, and name of every call that a command makes to a Kubernetes API server.
---

# Record Kubernetes calls

This records what `kubectl`, a controller, or any other client asks a Kubernetes API server: the verb, resource, namespace, and name.

```sh
telltale run http_proxy --mode mitm --upstream-ca cluster-ca.pem -- \
  sh -c 'kubectl --certificate-authority="$SSL_CERT_FILE" get pods -n shop'
```

```text
http_proxy #1 kubernetes LIST /shop/pods 200 OK 51ms
```

## Trust in both directions

Most clusters have their own certificate authority, so two things need setting:

| Setting | Why |
| --- | --- |
| `--upstream-ca cluster-ca.pem` | Telltale must trust the cluster |
| `--certificate-authority="$SSL_CERT_FILE"` | `kubectl` trusts only the authority in its kubeconfig, so it must be told to trust Telltale. Without this, it fails with `certificate signed by unknown authority` |

To save your cluster's authority to a file:

```sh
kubectl config view --minify --raw -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' | base64 -d > cluster-ca.pem
```

For other clients, point their certificate authority at the same file. Inside a pod, that replaces `/var/run/secrets/kubernetes.io/serviceaccount/ca.crt`.

## When it doesn't work

| You see | Cause |
| --- | --- |
| `401`, or `system:anonymous` is forbidden | Your kubeconfig signs in with a client certificate. That can't pass through `mitm`. Sign in with a token, use `connect`, or use an [endpoint](#give-a-program-access-without-its-credentials) |
| No records for a local cluster | Go programs, including `kubectl`, never use a proxy for `localhost` or `127.0.0.1`. Give the API server another name, which its certificate must include |

In the default `connect` mode, `kubectl` needs no extra settings and any sign-in works. You see only the server, duration, and bytes.

## What is recorded

| Field | Example |
| --- | --- |
| `operation` | `get`, `list`, `watch`, `create`, `update`, `patch`, `delete`, `deletecollection`, or `discover` |
| `decoded.kubernetes` | Group, version, namespace, resource, name, and subresource. Custom resources are included |
| `decoded.errorCode` | `NotFound` or `Forbidden` |
| `decoded.requestId` | The audit ID, to find the call in the cluster's audit log |

A watch is recorded when it ends.

:::warning
Answers are recorded too. If the command reads Secrets, their contents can end up in the records. Use `--bodies 0` to leave out all bodies.
:::

## Give a program access without its credentials

There is no Kubernetes connection type. Use an `http` connection, which can hold a token or a client certificate, and the cluster's authority:

```yaml
apiVersion: mission-control.flanksource.com/v1
kind: Connection
metadata: {name: cluster}
spec:
  http:
    url: https://kubernetes.example.com:6443
    bearer: {valueFrom: {onePassword: "op://ops/cluster/token"}}
    tls:
      ca: {valueFrom: {onePassword: "op://ops/cluster/ca"}}
```

For a client certificate, leave out `bearer` and add `cert` and `key` under `tls`.

[Set up the proxy](/proxies/credentials) with an endpoint for it, and give `kubectl` the placeholder as its token. Rules name the API's paths. These are for every caller that the proxy knows:

```yaml
endpoints: [cluster]
policy: |
  @id("discover")
  permit (principal, action == Action::"http:GET", resource)
  when {
    [Path::"/api", Path::"/apis", Path::"/api/v1"].contains(resource) ||
    (context.path like "/apis/*/*" && !(context.path like "/apis/*/*/*"))
  };

  @id("read-pods-in-shop")
  permit (principal, action == Action::"http:GET", resource)
  when { resource == Path::"/api/v1/namespaces/shop/pods" || context.path like "/api/v1/namespaces/shop/pods/*" };
```

Anything else is refused before it reaches the cluster:

```text
Error from server (Forbidden): telltale-proxy: http:GET on /api/v1/namespaces/other/pods is not permitted to this caller by any EgressPolicy for cluster (default deny)
```

`pods/*` also covers a pod's logs and `exec`. Still give the token as few permissions as possible in the cluster itself.

## Without a proxy

| You want | Use |
| --- | --- |
| Pod logs | [logs](/traces/logs), with a namespace and label selector |
| Metrics from a service in the cluster | [prometheus](/traces/prometheus), with a `portforward://` or `proxy://` address |
| HTTP and SQL of a Java application in a pod | [The Java agent](/java-agent) |

To record a pod's own traffic through a proxy, [run one that other programs can use](/concepts/proxies#use-a-proxy-from-another-program), and set the variables in the pod.
