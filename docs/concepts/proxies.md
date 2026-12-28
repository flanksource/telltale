---
description: How a command finds Telltale's HTTP and PostgreSQL proxies, how to use several, and when they stop.
---

# How proxies work

Telltale's proxies record what a command sends to other systems, without changes to its code. Telltale starts a proxy on your machine, tells the command to use it, and forwards everything to the real server.

```text
your command
 │
 ├─ HTTPS_PROXY ──► HTTP proxy ───────► web servers
 │                      │
 │                      └─ records ─► run
 │
 └─ DATABASE_URL ─► PostgreSQL proxy ─► database
                        │
                        └─ records ─► run
```

| Proxy | Records | Guide |
| --- | --- | --- |
| HTTP | Requests and responses, or only which servers were contacted | [Record HTTP](/proxies/http) |
| PostgreSQL | SQL statements, their duration, rows, and errors | [Record PostgreSQL](/proxies/postgres) |

There is no proxy for other databases. For SQL Server, use [its own captures](/sqlserver). For any database that a Java application uses, use the [`agent` seam](/concepts/seams).

## How the command finds the proxy

Telltale sets environment variables for the command it starts.

| Proxy | Variables |
| --- | --- |
| HTTP | `HTTP_PROXY`, `HTTPS_PROXY`, and `NO_PROXY`, each in lower case too |
| HTTP with `mode: mitm` | Also the certificate variables, such as `SSL_CERT_FILE` and `NODE_EXTRA_CA_CERTS` |
| PostgreSQL | `DATABASE_URL`, `GAVEL_DB_DSN`, `PGHOST`, `PGPORT`, `PGUSER`, `PGDATABASE`, and `PGSSLMODE`, plus the one you name with `--env` |

A program that ignores these variables isn't recorded, and nothing fails: it connects directly. **An empty capture usually means this.** To see what the command gets:

```sh
telltale run http_proxy -- env
```

Because variables are set when a program starts, a proxy can't record one that is already running, or one that your command asks another service to start.

## Use several proxies

In a [trace definition](/concepts/definitions), each proxy has its own port and its own variables:

```yaml
spec:
  proxy:
    http:
      - name: all
      - name: partner
        mode: mitm
        export: {proxy: PARTNER_PROXY, ca: PARTNER_CA}
    postgres:
      - {name: orders, env: ORDERS_DSN, connection: orders}
      - {name: users, env: USERS_DSN, connection: users}
```

Here the command gets `HTTPS_PROXY` for the first, `PARTNER_PROXY` and `PARTNER_CA` for the second, and one address for each database. In a definition, a PostgreSQL proxy sets only the variables that it names, never `DATABASE_URL` unless you ask for it. Two proxies that set the same variable are refused.

## Use a proxy from another program

By default a proxy takes a free port that only your machine can reach, and stops with the command. To use it from a container or a program that you start yourself, choose the address and leave out the command. Save this as `shared-proxy.yaml`:

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: TraceDefinition
metadata: {name: shared-proxy}
spec:
  proxy:
    http: [{listen: "127.0.0.1:18080"}]
```

```sh
telltale run --definition ./shared-proxy.yaml
HTTPS_PROXY=http://127.0.0.1:18080 ./server    # in another terminal
```

If another program holds the port, the run fails to start.

:::warning
A proxy with `listen: 0.0.0.0:18080` can be used by anyone who can reach that port. An HTTP proxy can require callers to identify themselves: see [Identify callers](/proxies/credentials#identify-callers). A PostgreSQL proxy can't. It relies on the database's own login, and its traffic isn't encrypted.
:::

## When the proxy stops

Telltale waits briefly for open HTTP requests to finish, then closes every connection. Database connections are closed at once. The proxies stop when the command exits, so a program that it leaves running in the background loses its connections.
