# SQL Server captures

[`sql_xevent`](traces/sql_xevent.mdx) records statements through Extended Events, and [`sql_deadlock`](traces/sql_deadlock.mdx) records deadlocks. They use the same run stores, browser start form, result tables, filters, checkpoints, and exports as other captures.

## Capture events and deadlocks

Configure a SQL Server connection using the [connection configuration](https://github.com/flanksource/telltale#connections) and pass its `connection://name` reference. These captures need neither a local PID nor a command. An empty database filter selects the connection's database; `--databases '*'` selects all databases. Filters accept exact names, `*` wildcards, and `!` exclusions.

```sh
telltale run sql_xevent --connection connection://orders --min-duration 10ms --duration 30s
telltale run sql_xevent --connection connection://orders --session system_health --duration 30s
telltale run sql_deadlock --connection connection://orders --duration 1m --poll 5s
telltale run sql_deadlock --connection connection://orders --from 2026-10-28T08:00:00Z --to 2026-10-28T09:00:00Z
```

For managed XEvents, Telltale generates `telltale_<db>_<date>` from the connection's database and the UTC start time. Use `--session-name` to choose a different base name. Telltale appends a unique suffix, drains the capture, and drops the session it created. `--events` selects events. `--users`, `--apps`, `--hosts`, and `--databases` scope the server predicate. `--types` and `--tables` filter decoded statements. `--poll`, `--max-events`, and `--max-memory-kb` control polling and ring-buffer capacity. Lost or truncated events are reported.

`--session system_health` attaches to the existing event files from their current end. It leaves the session and its configuration running. Statement capture requires a managed session; `system_health` contains only the events SQL Server already records there. Managed sessions require permission to create and alter server event sessions. Reading existing sessions needs `VIEW SERVER STATE`, or `VIEW SERVER PERFORMANCE STATE` on SQL Server 2022+, and permission to read the event files.

Deadlock capture reads `system_health` without changing it. With no `--from`, it follows from the SQL Server clock and records the instance deadlock-counter delta. On stop, a nonzero delta makes it wait for the configured dispatch latency plus two seconds before the final file read; shutdown can therefore take longer than `--duration`. The counter is instance-wide, while database filters apply to graph participants. A counter reset fails the capture. A server with unbounded dispatch latency is refused.

`--from` starts a historical read that completes automatically. Timestamps are RFC 3339, the start is inclusive, and `--to` is exclusive; an omitted end uses server time. Only retained event files are available. Graphs are deduplicated by identity, include victim and participant statements, and retain the XML and decode error when a graph cannot be decoded.

## HTTP API and browser

`GET /api/traces/start` includes the schemas and defaults of both kinds. `POST /api/traces` accepts `duration` and `every`; `command` is optional for connection captures. For example:

```json
{"traces":{"sql_deadlock":{"enabled":true,"connection":"connection://orders","from":"2026-10-28T08:00:00Z","to":"2026-10-28T09:00:00Z"}}}
```

A kind may instead be an array of such objects, each its own capture with its own target and params; refusals of an element are reported at `/traces/<kind>/<index>`:

```json
{"traces":{"sql_deadlock":[{"enabled":true,"connection":"connection://orders"},{"enabled":true,"connection":"connection://billing"}]}}
```

Use the run's existing result and export routes to read stored rows. The generated `/api/openapi.json` also exposes the single-kind run commands.

## Verification

Set `COMMONS_DB_SQLSERVER_URL` only to a disposable SQL Server to run the live fixtures: they create and drop an XE session and a table, and deliberately cause a deadlock.

```sh
go test ./pkg/tracing/sqlserver/...
```
