---
description: Save the address and credentials of a system that Telltale connects to, without putting passwords in files.
---

# Connections

A **connection** is a saved address and its credentials. Captures refer to it by name, such as `connection://orders`, so passwords stay out of commands and trace definitions.

Connections are for systems that Telltale itself connects to. A [proxy](/concepts/proxies) records your application's own traffic, and usually takes the address from your application's environment instead.

## Save a connection

Each file holds one connection. Save this as `.connections/orders.yaml`:

```yaml
apiVersion: mission-control.flanksource.com/v1
kind: Connection
metadata: {name: orders, namespace: shop}
spec:
  mssql:
    host: {value: "db:1433"}
    database: {value: orders}
    username: {value: app}
    password: {valueFrom: {onePassword: "op://ops/orders/password"}}
```

Make the file readable by you alone, with `chmod 600`. Then check that Telltale finds it:

```sh
telltale connection list --type sql_server
telltale connection get connection://shop/orders
```

The reference includes the namespace, if the connection has one.

You can also add, edit, and test connections on the **Connections** page of the [web workspace](/web-ui).

## Where connections are read from

Telltale reads three folders. If two define the same namespace and name, the later one wins.

1. `~/.config/flanksource/connections`, shared by all Flanksource tools
2. `~/.config/telltale/connections`, for Telltale
3. `./.connections`, for the working directory

`$XDG_CONFIG_HOME` replaces `~/.config`.

## Keep credentials out of files

Use `valueFrom` in place of `value`. The credential is read when Telltale connects.

| Reference | Reads from |
| --- | --- |
| `onePassword` | 1Password, through the `op` command |
| `secretKeyRef` | A Kubernetes secret |
| `configMapKeyRef` | A Kubernetes config map |

The two Kubernetes references need access to a cluster.

## What uses a connection

| Connection | Used by |
| --- | --- |
| PostgreSQL or SQL Server | [sql_top](/traces/sql_top) |
| SQL Server | [sql_xevent](/traces/sql_xevent), [sql_deadlock](/traces/sql_deadlock), [sql_plancache](/traces/sql_plancache) |
| OpenSearch | [opensearch_top](/traces/opensearch_top) |
| Loki, CloudWatch, and other log stores | [logs](/traces/logs) |
| Any supported query source | [query](/traces/query) |
| GitHub, Anthropic, OpenAI, or HTTP | [Credential endpoints](/proxies/credentials) of the HTTP proxy |
| Redis or Valkey | [Session state](/server/storage#share-session-state) |

## Connections in a trace definition

List connections once under `spec.connections`. An entry that needs one and names none takes the only connection of its type. If there is none, or more than one, the definition is refused.

```yaml
spec:
  connections:
    - connection://checkout-sqlserver
    - name: orders
      type: postgres
      url: postgres://$(username):$(password)@localhost:5432/orders
      username: {valueFrom: {onePassword: op://dev/orders-db/username}}
      password: {valueFrom: {onePassword: op://dev/orders-db/password}}
```

The second one is defined in place, for that run alone, and is kept with the run in `traces/<run id>/connections`, with its references but not their values. A password written directly in a definition is refused, also in the URL. `secretKeyRef` needs a cluster, so use `onePassword` or a stored connection for a run on your machine.

This doesn't apply to `proxy.postgres`: there, `connection` is only a label. See [Name the statements](/proxies/postgres#name-the-statements).
