# Trace definitions

A **trace definition** is a YAML file that says what to record. It leaves out what changes each time: the command or process, and how long to record.

Save this as `.telltale/traces/checkout.yaml`:

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: TraceDefinition
metadata: {name: checkout}
spec:
  proxy:
    http: [{mode: mitm, hosts: [api.example.com]}]
    postgres: [{env: ORDERS_DSN}]
  collect:
    process: {resources: [{interval: 1s}]}
```

Check the file, then use the definition by name:

```sh
telltale definitions validate .telltale/traces/checkout.yaml
telltale run --definition checkout -- ./bin/checkout-service
```

## The three sections

| Section | Holds | Effect on your application |
| --- | --- | --- |
| `proxy` | [HTTP and PostgreSQL proxies](/concepts/proxies) | Its traffic goes through Telltale |
| `instrument` | Captures inside the runtime, such as Java Flight Recorder or managed SQL Server sessions | Changes the running application or database |
| `collect` | Process data, logs, metrics and queries | Only reads |

## Where definitions are read from

Telltale uses the first one it finds: `.telltale/traces/<name>.yaml` in the working directory, then `~/.config/telltale/traces/<name>.yaml`, then those built in. `--definition` also takes a path to a file. Either way, the file name must match `metadata.name`.

`telltale definitions list` shows which are in effect, and from where.

## Run it

| What to record | Command |
| --- | --- |
| A command | `telltale run --definition checkout -- ./server` |
| A running process | `telltale run --definition checkout --pid 4242` |
| Neither: the host, or proxies for other programs to use | `telltale run --definition checkout --duration 5m` |

The run keeps a copy of the definition, so later edits don't change what a recorded run says it did.

The [examples](https://github.com/flanksource/telltale/tree/main/examples/definitions) include definitions for Java, Go and Node.js, and one that uses every section.
