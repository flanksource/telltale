---
description: Record the SQL statements that a command runs through a local PostgreSQL proxy, without changes to the database.
---

# Record PostgreSQL with a proxy

This records the SQL that a command runs, through a [proxy](/concepts/proxies) between it and the database. It works with any PostgreSQL client, and needs no change to the database.

```sh
export ORDERS_DB_URL='postgres://app:secret@localhost:5432/orders'
telltale run pg_proxy --env ORDERS_DB_URL -- go test ./...
```

Telltale reads the real address from `ORDERS_DB_URL`. The command sees the same variable with the proxy's address in it:

```text
postgres://app:secret@127.0.0.1:58672/orders?sslmode=disable
```

The user, password, and database stay the same, so the command signs in to the database as itself.

## Choose the database

Telltale takes the first of these:

1. `--dsn 'postgres://…'`, which can contain variables, such as `postgres://$DB_USER:$DB_PASSWORD@db:5432/orders`
2. The variable named by `--env`
3. `GAVEL_DB_DSN`
4. `DATABASE_URL`

If you name a variable that isn't set, the run is refused. It doesn't fall back to another database.

The proxied address is exported as `DATABASE_URL`, `GAVEL_DB_DSN`, and the `PG…` variables that `psql` and `libpq` read, plus the variable you named. To set only certain variables, use `--export`.

## What is recorded

| Recorded | Notes |
| --- | --- |
| Each statement, with its duration | Including prepared statements |
| Rows | `-1` if the database didn't report a number |
| Errors | The database's severity and message. A failed connection is recorded too |
| Values | Only with `--params`. They hold your data, and may hold secrets. Values that the client sends in binary aren't readable |

Without `--params`, a prepared statement shows `$1` in place of its value. Values that your application writes into the SQL text itself are always recorded.

Telltale stops recording after 20,000 statements, and marks the run as truncated. Change that with `--max-statements`. The command keeps working, as it does with a single message over 1 MiB, which is passed on but not recorded.

### Record only slow statements

```sh
telltale run pg_proxy --env ORDERS_DB_URL --min-duration 100ms -- ./server
```

Faster statements aren't recorded, even if they fail. They don't count towards the maximum either. A failed connection is always recorded. In a definition, use `minDuration: 100ms`.

## Encryption

**The database must accept connections without encryption (TLS).** The proxy reads the SQL, so it turns TLS off on both sides: it sets `sslmode=disable` for the command, and connects to the database unencrypted.

This is fine for a database on your machine or in a local container. Many hosted databases refuse it. For those, use a tunnel that handles the encryption, and point Telltale at its local end:

```sh
ssh -N -L 5433:localhost:5432 db-host &
export ORDERS_DB_URL='postgres://app:secret@127.0.0.1:5433/orders'
telltale run pg_proxy --env ORDERS_DB_URL -- ./server
```

`kubectl port-forward`, or your cloud provider's own database proxy, works in the same way.

Don't use the proxy across a network that you don't trust. The password and your data could be read on the way.

## Record several databases

Use a [trace definition](/concepts/definitions), with one proxy for each variable that your application reads:

```yaml
spec:
  proxy:
    postgres:
      - {env: ORDERS_DSN, connection: orders}
      - {env: USERS_DSN, connection: users, params: true}
```

In a definition, `env` is required, and only that variable is changed. If your application reads `DATABASE_URL`, write `env: DATABASE_URL`.

### Name the statements

`connection` is the label in the **connection** column of the records. It isn't a [stored connection](/concepts/connections), and it doesn't choose the database: `env` or `dsn` does. The default label is `proxy`.

## Problems

| You see | Cause |
| --- | --- |
| `$ORDERS_DB_URL is not set` | The variable must be set where you run Telltale, not only inside the command |
| No statements | The command reads its address from another variable or a file. Name the right one with `--env` |
| `CONNECT db:5432` with an error | Telltale couldn't reach the database |
| The database refuses the connection without encryption | It requires TLS. See [Encryption](#encryption) |
| `dsn must be a postgres:// URL` | Telltale needs the URL form, not `host=… user=…` |

## Other databases

| Database | Use |
| --- | --- |
| SQL Server | [SQL Server captures](/sqlserver) |
| Any database, from a Java application | [sql](/traces/sql) with an agent. It works with JDBC and R2DBC, and TLS stays on |
| Any PostgreSQL, whoever sent the SQL | [sql_top](/traces/sql_top) shows what is running now, through a [connection](/concepts/connections) that can use TLS |

See every option and field of [sql](/traces/sql).
