---
description: Everything that Telltale can record, with a page for the options and fields of each kind.
---

# Trace kinds

Each trace kind records a particular source. Run one with `telltale run <kind>`, or combine several in `telltale trace run` with a flag for each, such as `--http-proxy --process`. Run `telltale run <kind> --help` for the complete, schema-derived flags for your installed version.

The target [seam](/concepts/seams) determines what is observed: `process` follows a command or a process ID (PID), `host` observes host resources or remote services, `connection` uses a configured database, `proxy` routes a command through a local proxy, `agent` observes an instrumented agent, and `self` observes Telltale's own instrumented sources. A self capture does not automatically record the command's activity.

| Kind | Records |
| --- | --- |
| [entity](/traces/entity) | Entity operations of an application built with clicky |
| [exec](/traces/exec) | Instrumented command executions |
| [goprof](/traces/goprof) | Go profiles at checkpoints |
| [http](/traces/http) | HTTP exchanges |
| [http_proxy](/traces/http_proxy) | HTTP exchanges of a command: `http` with `--seam proxy` already chosen |
| [http_top](/traces/http_top) | Active incoming and outgoing HTTP exchanges of an application with an agent |
| [jms](/traces/jms) | Message sends, receives, and processing in a Java virtual machine (JVM), with the Java Message Service (JMS) |
| [jms_top](/traces/jms_top) | JMS handlers and the messages they are processing |
| [jvm_jfr](/traces/jvm_jfr) | JVM profiling samples |
| [jvm_notifications](/traces/jvm_notifications) | Java Management Extensions (JMX) notifications and garbage collections |
| [jvm_ognl](/traces/jvm_ognl) | Periodic expression samples |
| [jvm_redefine](/traces/jvm_redefine) | Temporary Java replacements and restoration |
| [jvm_trace](/traces/jvm_trace) | Method values and nested calls |
| [llm](/traces/llm) | Instrumented calls to large language model (LLM) providers |
| [logs](/traces/logs) | Application logs |
| [opensearch_top](/traces/opensearch_top) | Active OpenSearch searches, cluster health, and node pressure |
| [pg_proxy](/traces/pg_proxy) | PostgreSQL statements of a command: `sql` with `--seam proxy` already chosen |
| [process](/traces/process) | Process startup metadata, resource deltas, and numeric metrics |
| [prometheus](/traces/prometheus) | Metrics scrapes |
| [query](/traces/query) | Query profile or provider results |
| [spans](/traces/spans) | Application or imported spans |
| [sql](/traces/sql) | Instrumented or proxied SQL statements |
| [sql_deadlock](/traces/sql_deadlock) | SQL Server deadlocks |
| [sql_plancache](/traces/sql_plancache) | SQL Server plan cost deltas |
| [sql_top](/traces/sql_top) | Running database requests or active JVM SQL executions |
| [sql_xevent](/traces/sql_xevent) | SQL Server Extended Events |
| [stacks](/traces/stacks) | Process stacks at checkpoints |
| [task](/traces/task) | Tasks of an application built with clicky |
| [terminal](/traces/terminal) | Terminal events supplied by a host |

Runs are stored in the data directory. Use `telltale trace list --kind <kind>` to find runs, and `--follow`, `--tui`, or `--ui` to inspect captures while recording. Some kinds require an instrumented application, a connection, or external tools; their pages explain the relevant prerequisites.
