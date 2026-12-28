---
description: Where a capture gets its data, what each place needs from your application, and how to choose one.
---

# Seams

A **seam** is the place where a capture gets its data. The same kind can often be recorded at several seams. For example, `sql` can be recorded inside an application, or by a proxy in front of its database.

| Seam | Telltale gets the data from | Your application needs |
| --- | --- | --- |
| `proxy` | A local proxy that the command connects through | To read its proxy or database address from the environment |
| `agent` | An agent inside the process | The Telltale Go SDK, or a Java virtual machine (JVM) that the [Java agent](/java-agent) can attach to |
| `process` | The operating system, by watching a process and its children | Nothing |
| `host` | The machine, or a service it can reach, such as a log store | Nothing |
| `connection` | A database, through a [stored connection](/concepts/connections) | Nothing. The database user needs permission to read activity |
| `self` | Telltale itself, or the program that embeds it | Nothing |

`self` never records your command. If a capture stays empty, check that it isn't using this seam.

## Choose a seam

| You want | Use |
| --- | --- |
| The requests of a command, without changing it | `proxy`: [HTTP](/proxies/http) |
| The SQL of a command that uses PostgreSQL | `proxy`: [PostgreSQL](/proxies/postgres) |
| The SQL or HTTP of a running JVM, whatever the database | `agent` |
| What a database is running, whoever sent it | `connection`: [sql_top](/traces/sql_top), or [SQL Server captures](/sqlserver) |
| CPU, memory, files, and sockets | `process` or `host` |

A proxy sees only what goes through it, so it can't be added to a process that is already running. An agent can.

## Set the seam

Each kind has a default. Choose another with `--seam`:

```sh
telltale run http --seam proxy -- ./server
telltale run http --agent checkout --duration 1m
telltale run process --pid 4242
```

`http_proxy` and `pg_proxy` are `http` and `sql` with the proxy already chosen. With `--pid`, Telltale uses an agent if that process has one for the kind, and otherwise watches the process from outside. A seam that the kind doesn't support is refused, and the error lists those that it does.
