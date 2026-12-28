---
description: Save a set of captures as a YAML file, and run it, or a built-in one, by name.
---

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
| `collect` | Process data, logs, metrics, and queries | Only reads |

## Where definitions are read from

Telltale uses the first one it finds: `.telltale/traces/<name>.yaml` in the working directory, then `~/.config/telltale/traces/<name>.yaml`, then those built in. `--definition` also takes a path to a file. Either way, the file name must match `metadata.name`.

| Command | Shows |
| --- | --- |
| `telltale definitions list` | Which definitions are in effect, where each one comes from, and how many captures it has |
| `telltale definitions get checkout` | The file, and the name and connection that each entry ends up with |
| `telltale definitions validate ./checkout.yaml` | The errors in a file, and where they are. It exits with an error if there are any |
| `telltale definitions crd` | The Kubernetes CustomResourceDefinition (CRD), as YAML |

With the CRD installed, a cluster accepts these files, so you can keep them beside your other resources. Telltale itself reads definitions from files only, never from a cluster.

## Entries

Each section holds lists of captures, grouped by platform:

| Section | Groups |
| --- | --- |
| `proxy` | `http` and `postgres` |
| `instrument` | `go`, `jvm`, and `sqlserver` |
| `collect` | `go`, `process`, `logs`, `query`, `host`, `prometheus`, `opensearch`, `postgres`, `sqlserver`, `clicky`, and `telltale` |

The group decides the [seam](/concepts/seams). To read a Go or Java process through a connected agent, give the entry an `agent`, with an `id` or a `selector`, and `wait: true` if the agent may connect later.

An entry can have a `name`. Without one, it gets the definition's name, its section, group, and type, and a number if the list has several. The name is on the capture as the label `telltale_entry`, beside `telltale_definition`.

`collect.process.tree` is a single object, not a list. It sets what Telltale records of the process tree in every run of a command or process. Only entries under `instrument` get permission to change the application.

For every field, see the [TraceDefinition reference](/reference/resources/tracedefinition). To use an entry without its own connection, see [Connections in a trace definition](/concepts/connections#connections-in-a-trace-definition).

## Run it

| What to record | Command |
| --- | --- |
| A command | `telltale run --definition checkout -- ./server` |
| A running process | `telltale run --definition checkout --pid 4242` |
| Neither: the host, or proxies for other programs to use | `telltale run --definition checkout --duration 5m` |

`every` under `spec` sets how often [checkpoint captures](/concepts/runs#live-and-checkpoint-captures) read, and `--every` overrides it.

The run keeps a copy of the definition, with a hash of its file as `resourceVersion`, so later edits don't change what a recorded run says it did.

## Built-in definitions

Telltale has three definitions of its own. Each is also a command that takes a process ID, or a command after `--`:

| Command | Records |
| --- | --- |
| `telltale ps 1234` | The process tree: each process's CPU, memory, disk use, open files, sockets, ports, connections, and environment |
| `telltale gops 1234` | The goroutines and heap of a Go process that runs a [gops agent](https://github.com/google/gops), every 30 seconds |
| `telltale clicky 1234` | What an application built with [clicky](https://github.com/flanksource/clicky) does: the commands it runs, its [entity operations](/traces/entity), [tasks](/traces/task), HTTP requests, and logs, and its heap every 30 seconds |

`gops` and `clicky` refuse a process without the agent that they need. For `clicky`, that is the Telltale agent of `github.com/flanksource/clicky/telltale`: the application calls its `telltale.Start`, or imports its `auto` package and runs with `TELLTALE_AGENT=1`.

```sh
telltale ps -- make build
telltale clicky 1234 --duration 1m --every 5s
```

`--definition ps` uses a file of yours with that name, if you have one. The commands always use the built-in definition.

## Use definitions from Go

The package `github.com/flanksource/telltale/pkg/definition` works with these files. `Decode` reads one and refuses unknown fields, `Validate` checks it without starting it, and `Apply` adds it to the options that [start a run](/go-sdk#run-recordings-from-go). `OpenStore` returns the files in effect, to list, read, save, and delete. Saving refuses a file that changed since you read it.

## Examples

The [examples](https://github.com/flanksource/telltale/tree/main/examples/definitions) include definitions for Java, Go, and Node.js, and one that uses every section.
