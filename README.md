# Telltale

A Flanksource Go CLI and HTTP server with a React frontend built with Vite and Clicky UI.

## Install

Each [release](https://github.com/flanksource/telltale/releases/latest) has `telltale` for macOS and Linux. For a Mac with Apple silicon:

```sh
curl -fsSL https://github.com/flanksource/telltale/releases/latest/download/telltale_darwin_arm64.tar.gz | tar -xz telltale
./telltale serve
```

The others are `telltale_darwin_amd64.tar.gz`, `telltale_linux_amd64.tar.gz` and `telltale_linux_arm64.tar.gz`, with their checksums in `checksums.txt`. With Go 1.27.1 or later, `go install github.com/flanksource/telltale/cmd/telltale@latest` works too. `ghcr.io/flanksource/telltale` is the image for Linux on amd64.

## Build from source

Install Go 1.27.1, a JDK (17 or 21 recommended for builds), Node 24, pnpm 11.22.0, [Task](https://taskfile.dev/installation/), Gavel, and actionlint. The root `packageManager` field pins pnpm; enable your package manager's version management before installing.

```sh
make setup
make build
.bin/telltale serve
```

Open `http://localhost:8080`. The server exposes `/health` and `/api/openapi.json`. Use `--host` and `--port` to change the API listener; port `0` requests a free port. `--version` reports the build version, which defaults to `dev` outside releases.

## Tracing a command

`telltale trace run` runs a command under trace and keeps what it recorded in a run store at `traces/<run id>` under the data dir: `--data-dir`, by default `$XDG_CACHE_HOME/telltale`, else the OS cache dir (`~/Library/Caches/telltale` on macOS, `~/.cache/telltale` on Linux). Telltale writes nothing relative to the working directory; see [Where telltale keeps its data](#where-telltale-keeps-its-data). Each `--<kind>` flag (`--http-proxy`, `--process`, …) arms one capture at its defaults; its `--<kind>-<param>` flags (`--http-proxy-mode mitm`, `--sql-min-duration 50ms`) arm it with those params, and `--trace kind[:{json params}]` takes them as JSON; a proxy capture points the command at it through the environment it exports. With neither, the `http` proxy seam is armed. The process tree under telltale is always recorded.

`telltale trace attach` arms several kinds of a running process instead, through the telltale agent it embeds or by observing it: `telltale trace attach --sql --http --llm 4242`. The process is a pid or a name (`telltale trace attach --sql orders-api`): the one process whose executable has the name, else whose command line holds it; a name several processes match lists them. `-i` instead lists your processes to choose from. It takes the same `--<kind>` and `--trace` flags, limited to the kinds and params that reach a process, and runs until Ctrl+C, `--duration`, or the process exits.

```sh
# Record TLS traffic in full: the proxy terminates TLS with an ephemeral CA it exports to curl.
telltale trace run --http-proxy-mode mitm -- curl -sS https://example.com
telltale trace run --http-proxy --process -- ./server
telltale trace attach --sql --sql-min-duration 50ms --http --llm --duration 1m 4242
telltale trace list --status failed --since 2h
telltale serve
```

`telltale trace list` filters runs by `--query` (command, run id or `pid N`), `--status` (`running`, `succeeded`, `failed`, `unfinished`), `--kind`, `--since` and `--limit`. The 20 newest runs are kept. Set `-Phttp.har=<path>` on any command to capture telltale's own outbound HTTP as a HAR archive. `telltale trace run --help` lists every trace kind with its params.

### Following armed captures

Every run form, including definitions and presets, accepts `--follow` to print records from every capture it arms. Use `--format ndjson` for one complete JSON record per line or `--format ansi` (`pretty` also works) for readable terminal output. NDJSON stdout contains records only; command output and the final summary go to stderr. Each record identifies its run, capture kind, stream, local sequence and timestamp, and keeps the native fields under `record` so payload fields cannot collide with that identity.

```sh
telltale trace run --follow --format ndjson -- curl -sS https://example.com
telltale run --definition checkout --follow --format ansi -- ./service
telltale run --definition checkout --tui -- ./service
telltale run --definition checkout --ui --sort timestamp -- ./service
```

`--tui` opens a full-screen monitor with a tab per enabled kind and separate **Stdout** and **Stderr** tabs. Switch tabs with Tab/Shift+Tab; use arrows or j/k to scroll, `s` to change record order, `n`/`p` to page, Enter for details, space to pause, `r` to refresh, and `q` to quit. Each kind shows its capture summary above schema-based record columns. Command output is stored separately in `stdout.log` and `stderr.log`; Home/End and `n`/`p` browse large output in bounded blocks. The viewer owns terminal input and remains open after capture completion. `--ui` opens a loopback web server showing that run's armed captures and remains available until Ctrl+C.

The normal server uses the same paged viewer and `GET /api/traces/{run}/records` API. `kind` and `stream` narrow the armed captures, `sort=seq|timestamp` selects ascending order, `limit` defaults to 100 (maximum 500), `from`/`until` bound record time, and `cursor` continues a frozen sequence window. `follow=1` streams SSE; add `format=ndjson` for NDJSON. SSE reconnects carry independent stream positions through `Last-Event-ID`. Sequences are local to each stream: live arrivals interleave while preserving each stream's order. Timestamp ordering applies to pages and reorderable views; late live terminal records print immediately.

### Replaying recorded traces

`telltale trace replay <run-id> [run-id...]` reads saved captures without executing their commands. Add `--ui` for a local viewer with a run selector, `--tui` for an interactive terminal, or `--format ndjson --sort timestamp` for merged records. New IDs use up to nine dash-free hostname characters followed by a compact UTC timestamp, such as `buildhost20261107T123000Z`; same-second collisions receive `_2`, `_3`, and subsequent suffixes. See [replay commands and ID format](docs/replay.md).

### One kind at a time, or a running process

`telltale run <kind>` arms a single trace kind, its params as flags. There is one subcommand for every kind in the registry, which `pkg/traces` fills in `init()` before the CLI is built, so a kind registered by another package's `init()` gets its own command with no CLI change. `telltale run <kind> --help` shows what the kind records, its flags with their defaults and choices, the variables it exports and examples.

Flag types, descriptions, defaults, choices, and required inputs come from the kind's parameter schema and also describe the generated arguments in `/api/openapi.json`. Nested fields use kebab-case flags such as `--environment-keys`; string maps take comma-separated `key=value` pairs, such as `--levels worker=debug,api=info`, and maps with arbitrary values take a JSON object, such as `--options '{"limit":100}'`. The goprof checkpoint schema describes `--profile`, `--seconds`, and `--source`, with defaults from the registered checkpoint. Common run controls remain `--data-dir`, `--duration`, and `--every`.

In a terminal, `telltale run <kind>` opens a form for missing required parameters. For example, `telltale run sql_top --duration 30s` lets you pick a configured Postgres or SQL Server connection. Use `-i` to open the full argument form, or supply required flags explicitly in scripts.

```sh
telltale run http --seam proxy --mode mitm --hosts '*.example.com' -- curl -sS https://api.example.com
telltale run sql --seam proxy --env ORDERS_DB_URL --params -- go test ./...
telltale run stacks --every 10s -- ./server          # dump the server's stacks every 10s
telltale run process --pid 1234 --facets sockets --duration 1m
```

Kinds that observe a process tree (`process`, `stacks`, `goprof`) can attach to a running process with `--pid`, recording until Ctrl+C, `--duration`, or the process exits; the process is left running. The `http` and `sql` proxy seams work on a command they are pointed at; their agent seams attach to instrumented processes. `stacks` and `goprof` read at checkpoints: every `--every`, and once as an attached run stops. A checkpoint that fails fails the run, listed under `checkpointErrors`.

The built-in [trace definitions](#trace-definitions) are named runs of several kinds, each a top-level command:

| Command | Records |
|---|---|
| `telltale ps <pid>` | the process tree with each process's CPU, memory, disk IO, open files, sockets, ports, connections and environment |
| `telltale clicky <pid>` | everything a clicky process's [clicky/telltale](https://github.com/flanksource/clicky/tree/main/telltale) agent observes: its executions, entity operations, tasks, commons HTTP and commons logs; a process without the agent is refused |
| `telltale gops <pid>` | the goroutines and heap profile of a Go process running a [gops agent](https://github.com/google/gops), every 30s; the agent is found from its port file (`$GOPS_CONFIG_DIR/<pid>`), and a process without one is refused before the run starts |

`telltale profile <pid>` answers why a process is hot without recording anything. It profiles the process once, from the best source it has, ranks its functions, and says which source it used and why better ones were unavailable:

| Process | Source | Measures |
|---|---|---|
| embeds the telltale Go agent | the agent | CPU time |
| Go | its gops agent | CPU time |
| Java | Flight Recorder, with `--attach` | samples of threads running Java code |
| Node.js | V8's profiler over the debugger, with `--attach` | samples of the main thread |
| Python, Ruby | [py-spy](https://github.com/benfred/py-spy), [rbspy](https://github.com/rbspy/rbspy), when on `PATH` | samples of busy threads |
| any other, or when those are unavailable | `perf` on Linux, `sample` on macOS | CPU time on Linux, wall-clock samples on macOS |

By default the process is only read. `--attach` allows the sources that change it: a Flight Recorder recording, or SIGUSR1, which opens Node.js's debugger on `127.0.0.1:9229` to any local program. Both are undone when the profile ends. On Linux, `kernel.perf_event_paranoid` above 2, Debian's and Ubuntu's setting, needs `CAP_PERFMON`; in a container the seccomp profile must also allow `perf_event_open`.

`--syscalls` ranks the system calls a Linux process makes instead: how often, the total and average time in each, and its errors. The time includes waiting, so a blocking call such as `epoll_wait` or `futex` at the top is not CPU use. They come from `perf trace`, which reads the kernel's tracepoints and usually needs root; `--attach` also allows `strace`, which stops the process at every call. On macOS only `dtrace` counts them, as root, and telltale does not run it.

`ps` and `gops` also take `-- command [args...]`. They are `pkg/definition/builtin/ps.yaml` and `gops.yaml`.

`telltale serve` mounts the runs of the data dir at `/api/traces`, and the web UI starts, stops, filters and shows them, live while they run:

The overview at `/` combines OpenTelemetry trace summaries and recorded trace runs in one list, newest first. Use **All activity**, **OpenTelemetry traces**, or **Recorded runs** and filter by service, command, ID, status, or capture kind. The trace source and time window apply to OpenTelemetry results; recorded runs show the retained run history. Filters stay in the URL. Select a trace to open its span view, or a run to open its captures and process header; existing `/?run=<id>` links select that run. **Record a run** opens the recording form in a dialog, and the run it starts opens in place of the list. A source failure is shown explicitly while the other results remain available.

A run's detail has **Top**, **History**, **Tasks**, **Captures** and **Process details** tabs, each shown when the run has something for it. **Captures** lists each capture with its kind, stream, target seam and summary, an **Export** menu of the kind's formats and **Open in query**, which opens the capture's records at `/records/<run>/<kind>/<stream>`. A run started from a trace definition links to that definition. The read-only viewer that `--ui` opens shows neither **Open in query** nor the definition link.

| Route | Does |
|---|---|
| `GET /api/traces?q=&status=&kind=&since=&limit=` | Lists runs, newest first (`since` is RFC 3339) |
| `GET /api/traces/start` | The start form: a JSON schema and its defaults |
| `POST /api/traces` | Starts `{"command": "...", "tree": {"facets": false}, "traces": {"http": {"enabled": true, "target": {"seam": "proxy"}, "mode": "mitm"}}}`, or a stored definition: `{"definition": "checkout", "command": "...", "duration": "20s"}` (`command`, `pid` or neither for a host run; `traces` and `definition` exclude each other). The command runs with `sh -c` in the work dir and its output goes to `stdout.log` and `stderr.log` in the run's store, named by the optional `output` metadata. A refused request is a 400 `{"errors": [{"instancePath", "message"}]}` |
| `/api/traces/definitions/...` | The trace definitions: see [Trace definitions](#trace-definitions) |
| `DELETE /api/traces/<run id>` | Stops a run the server is running |
| `/api/traces/<run id>/api/v1/...` | The run's records, exports and checkpoints, live from its running captures |

`POST` and `DELETE` run commands, so they take only same-origin requests, and `POST` takes only an `application/json` body. A start's `traces` compile as the entries of an inline definition named `adhoc` (each kind's params placed in the one typed list of its kind and seam that carries them all), so they are checked and labelled as a stored definition's are; any registered kind may be armed this way, a host kind such as `prometheus` included.

See [SQL Server captures](docs/sqlserver.md) for XEvents and historical and live deadlocks, [jvm_jfr](docs/traces/jvm_jfr.mdx) for local JFR, and [Install the Java agent](docs/java-agent.md) for SSH and Kubernetes.

See [JVM diagnostics](docs/jvm-diagnostics-port.md) for JMX, OGNL/Groovy, watch/trace, class redefinition, hot extensions and the standalone diagnostic WAR.

### Trace definitions

A `TraceDefinition` says what telltale traces, apart from any one run of it: a run adds the command or pid, its duration and, optionally, how often its checkpointed captures are read. It is a CRD-compatible resource (`crds/telltale.flanksource.com_tracedefinitions.yaml`, generated by `make generate`), so it `kubectl apply`s cleanly, but telltale reads it from files only: `.telltale/traces/<name>.yaml` in the working directory, then `~/.config/telltale/traces/<name>.yaml`, then the read-only built-ins. The file name is its `metadata.name`.

```yaml
apiVersion: telltale.flanksource.com/v1alpha1
kind: TraceDefinition
metadata: {name: checkout}
spec:
  every: 30s
  connections: [connection://checkout-sqlserver]
  proxy:
    http: [{mode: mitm, hosts: [api.example.com]}]
    postgres: [{env: ORDERS_DSN}]
  instrument:
    go: {pprof: [{profile: mutex}]}
  collect:
    go: {gops: [{}]}
    process: {tree: {facets: true}}
    prometheus: {scrape: [{endpoints: [http://localhost:8080/metrics]}]}
    sqlserver: {deadlockReport: [{}]}
```

Captures sit in three sections:

| Section | Holds |
|---|---|
| `proxy` | the proxies the command is routed through, each on its own `listen` port and exporting its own variables (`export`); a postgres proxy exports the proxied DSN under its `env` alone |
| `instrument` | captures that change the target's runtime: Go mutex/block profiles, JFR and async-profiler recordings, managed SQL Server XE sessions; only these may set `allowMutation` |
| `collect` | captures that only read, grouped by platform: `go`, `process`, `logs`, `query`, `host`, `prometheus`, `opensearch`, `sqlserver`, `telltale` |

Each list entry takes its kind's own options, typed; the group implies the seam (`process` the execution's process, `host`, `sqlserver` the connection, `telltale` telltale itself), and a `go` or `jvm` entry reads through a connected agent when it sets `agent: {id | selector, wait}`. An entry's `name` is optional and defaults to `<definition>-<section>[-<group>]-<type>`, plus `-<n>` in a list of several; it labels the capture's session `telltale_entry`, beside `telltale_definition`. `collect.process.tree` configures the run-wide process tree every command or pid run records.

An entry that names no `connection` takes the one connection of its type in `spec.connections`; none or several of that type is refused, naming them. A default is a `connection://<name>` reference to the connection store, or an inline connection whose credentials are references only: `username: {valueFrom: {onePassword: op://vault/item/field}}`, with `$(username)`/`$(password)` placeholders in its URL. A literal value or URL userinfo is refused. `onePassword` resolves on a local run through the `op` CLI; `secretKeyRef` needs a cluster, so a local run references a stored connection instead. Inline connections are written to the run's store (`traces/<run id>/connections`) as one more layer over the connection store, for that run alone.

`collect.query.<provider>` reads a commons-db query provider (`sql`, `prometheus`, `opensearch`, `http`, `postgrest`, `bigquery`, `jaeger`, `opentelemetry`, `cloudwatchMetrics`) or a saved `profile` from `<config dir>/profiles`, over the run's window: once, `untilStopped`, or `every` interval.

See [examples/definitions/checkout.yaml](examples/definitions/checkout.yaml) for a run of every section and [logs-and-queries.yaml](examples/definitions/logs-and-queries.yaml) for a host-only definition. In Go, `definition.Decode` reads one strictly, `definition.Validate` checks it without starting it (the `$VAR`s a proxy reads are read at start), `definition.Apply` turns it and a `telltale.StartOptions` into the run, and `definition.Store` lists, gets, puts (refusing a stale `resourceVersion`) and deletes the files.

```sh
telltale definitions list                       # each definition in effect, its layer and per-section counts
telltale definitions get checkout               # its file, and each entry's resolved name and connection
telltale definitions validate ./checkout.yaml   # static errors at their JSON pointers; exits non-zero on any
telltale definitions crd > crd.yaml             # the CustomResourceDefinition
telltale run --definition checkout -- ./bin/checkout-service
telltale run --definition ./logs-and-queries.yaml --duration 5m   # no command or pid: a host run
```

`--definition` takes a stored name, or a path to a `.yaml` file (named by its `metadata.name`). The run records the definition's name, `resourceVersion` (a hash of its file) and resolved spec under `definition` in its `run.json`, so a later edit never rewrites a recorded run.

`telltale serve` serves the definitions under `/api/traces/definitions`; writes take only same-origin requests:

| Route | Does |
|---|---|
| `GET /api/traces/definitions` | `[{name, layer, path, resourceVersion, description, counts: {proxy, instrument, collect}, problem?}]`, `layer` one of `cwd`, `global`, `builtin`; `problem` is why a file is unreadable |
| `GET /api/traces/definitions/schema` | `{schema, lists, layers}`: the CRD's `openAPIV3Schema`, every typed list (`{path, section, group, type, kind, title, description}`) and the layers (`{name, writable, dir}`) |
| `GET /api/traces/definitions/<name>` | `{name, layer, path, resourceVersion, definition, yaml, entries}`, each entry `{pointer, path, kind, name, defaultName, connection}`; 404 for one no layer has, 422 for an unreadable file |
| `POST /api/traces/definitions/validate` | `{definition}` (a TraceDefinition as JSON, or its YAML as a string): 200 `{errors, entries}` from static validation; 400 for a body that does not decode |
| `PUT /api/traces/definitions/<name>` | `{layer, resourceVersion, definition}` writes `<layer dir>/traces/<name>.yaml` (`resourceVersion: ""` creates); 200 as `GET`, 409 `{error, resourceVersion}` when it exists or changed since read, 400 `{name, errors}` for an invalid definition, a `metadata.name` that is not `<name>`, or the read-only `builtin` layer |
| `DELETE /api/traces/definitions/<name>?layer=&resourceVersion=` | 204; 409 when it changed since read; 404 when the layer does not have it |

### Prometheus metrics

`telltale run prometheus` configures VictoriaMetrics to scrape Prometheus exporters. Each data directory has its own instance. Run alone it needs no command and scrapes until Ctrl+C or `--duration`.

```sh
telltale run prometheus --endpoints http://localhost:8080/metrics --interval 5s --duration 1m
telltale run prometheus --endpoints http://localhost:9100/metrics,http://localhost:9090/metrics --labels env=dev
telltale run prometheus --endpoints port-forward://metrics-exporter.monitoring:9100/metrics --duration 1m
telltale run prometheus --endpoints proxy://metrics-exporter.monitoring:9100/metrics --duration 1m
```

The first capture installs VictoriaMetrics and starts it on a free loopback port. Every endpoint has its own `--interval` (at least 1s, default 15s) and `--timeout` (at most the interval, default the shorter of 10s and the interval). Endpoints can be direct HTTP(S) URLs, Kubernetes port-forwards (`portforward://` or `port-forward://`), or Kubernetes API proxies (`proxy://`). Use URLs without embedded credentials or fragments. Telltale uses its Kubernetes identity for the inline endpoints and passes exporter query parameters along with each scrape. The capture reports target health, and VictoriaMetrics stores the samples directly for 15 days. An unreachable VictoriaMetrics instance fails the capture.

Samples carry `telltale_run`, `telltale_stream`, and `telltale_endpoint` plus `--labels`. The run shows the VictoriaMetrics URL and the PromQL selector for its series. The Query page exposes the read-only `telltale-prometheus` connection. You can also query the printed VictoriaMetrics URL directly.

```sh
curl -sG http://localhost:<port>/api/v1/query --data-urlencode 'query={telltale_run="run-2026-10-31T10-00-00Z"}'
```

To keep samples queryable between captures, start `telltale serve --prometheus` first and use the same `--data-dir` for both commands. Each run removes its own targets when it ends. Stopping `serve` shuts down the instance it started. A standalone run starts and stops its own instance when needed. Both modes reopen the same VictoriaMetrics database on restart. On upgrade, VictoriaMetrics starts with new samples and the previous Prometheus database stays under `services/prometheus`.

### Process groups: `telltale top`

`telltale top` sorts every process on the host into the tool that owns it and shows what each one uses, refreshed in place every `--every` (default 2s). A process a rule matches starts a group under the group of its nearest ancestor that has one, so a `go test` that gavel runs for a claude session shows as `cmux ▸ claude ▸ gavel ▸ go-test`. Every other process joins its nearest ancestor's group, and a process matching the same rule as that group joins it rather than starting a new one: a test binary joins its `go test`, and Chrome's helpers join Chrome. Each group shows its total (itself plus the groups under it) for processes, CPU % (rated over at least a second), RSS, disk read and write per second, network in and out per second, and sockets. It also shows where the group runs: its checkout and branch, the claude or codex session it runs under, and its cmux workspace and surface, each by name. A session is found in its anchor's environment, on a claude command line (`--session-id`, `--resume`), or, for codex, in the rollout file it holds open. Its title is the one captain gives it (the agent's own title, its slug, or its opening prompt), read from its transcript in the background and again once a minute when the transcript has changed. cmux's workspace and surface titles come from `cmux tree`.

```sh
telltale top                                   # live, nothing kept
telltale top --groups claude,vitest --sort mem # only these groups and those under them
telltale top --all                             # also the processes no tool holds: other ▸ <program>, system ▸ <program>
telltale top --net                             # with network bytes (nettop, darwin)
telltale top --once --format json              # one frame, once CPU can be rated
telltale top --record --duration 10m           # record into the data dir
telltale trace list --kind process
```

Use `--group-by repo`, `--group-by worktree`, `--group-by claude-session`, or `--group-by slots` to collect tool groups into expandable buckets; `--group-by tree` is the default process tree. Slot grouping puts each gavel process in the gavel slot pool it holds (its repository's project pool before the global one), with the tests it runs under it. A gavel holding no slot goes under `<pool> (waiting)` for the pool it is queued on. Repository grouping combines a main checkout and its linked worktrees using their shared Git directory, while worktree grouping keeps each checkout separate and shows its branch. Claude session grouping uses the full session ID and displays its title when available; tools inherit their ancestor's session until another agent session begins. Missing metadata stays visible under `Unattributed`. Bucket totals count each tool group's own usage once and preserve unknown measurements.

Press `b` in the terminal to cycle grouping without restarting sampling. The web `/top` page offers the same modes through **Group by**, persists the choice in `topGroupBy`, and applies it to tables and trends. Recordings retain raw tool groups, so grouping can change during playback; older recordings without shared Git directory metadata remain unattributed in repository mode, while their recorded checkout paths still support worktree grouping. For example, `telltale top --group-by repo --once --format json` prints one grouped frame, and `telltale top --group-by worktree --record --duration 1m` records raw groups while showing worktree buckets in an interactive terminal.

In a terminal, `telltale top` takes the whole screen. The header shows the host's CPU split between processes (user), the kernel (system) and idle time and load, bars for memory and swap, and the disks' read and write IOPS and throughput. The title ends with telltale's own overhead: the CPU it and the commands it runs each tick (`ps`, `launchctl`) use, and how long a tick takes; JSON frames carry it as `overhead`. The groups fill the rest of the window as a tree, and the origin and context columns appear only when the window is wide enough. Keys: `↑↓` (or `j`/`k`, `g`/`G`, PgUp/PgDn) move; `←→` and space fold; `enter` lists the selected group's own processes in the tree, nested by parent process, with a process whose parent is outside the group marked `↰` and a process a gavel task runs under that task (a group's processes are otherwise only counted: a process no rule matches joins its nearest grouped ancestor); `f` opens the pane below the tree that lists the selected group's processes and those of every group under it; `s` cycles the sort column and `S` reverses it; `/` filters by name, command, repo, owner or launchd label; `o` shows the processes no tool holds; `n` reads network bytes; `q` quits. When stdout is not a terminal, or with `--once`, it prints one frame instead.

Gavel groups also show what their gavel process is doing, read from the status each running `gavel test`, `gavel lint` and `gavel fixtures` publishes (via `github.com/flanksource/gavel/sdk/status`). The gavel row shows the machine-wide slots it holds (`●global`) or waits for (`⧗acme`). Under it, each task group with work gets its own row with a progress bar, finished of total and failures (for example `packages [██▓▒░░░░] 12/40 ✗2`; █ finished, ▓ failed, ▒ running, ░ pending), and each task it is running gets a row under that (`▶ go test ./pkg/a 42s`). The gavel rule is `skipAncestry`: the group of the process a task runs moves under that task's row, found by pid, even when the process is detached and not under gavel in the process tree. Groups no task claims stay under the gavel. The header's `SLT` line adds up every pool those processes use: held of limit and how many wait. The file is polled each second until the process opens its status socket, after its first 30 seconds, and is streamed from then on. JSON frames carry each group's `gavel` status and the frame's `slots`. Run `gavel slots` for the same pools from gavel itself.

CPU hogs are highlighted when their CPU use exceeds 25% of all logical cores: on an 8-core host, the threshold is strictly greater than 200% in the per-core CPU column. In the terminal, open the process list with `enter`, choose a process with `[` / `]`, then press `x` to send SIGTERM or `r` to set its nice value to 10; `y` confirms and `n` / Escape cancels. On the web process page (`/top/<pid>` or `/top/<program>`), each row offers **Terminate** (SIGTERM), with **Force kill** (SIGKILL) and **Renice…** in its menu. Each asks for confirmation, naming the process, its PID and its command; Renice takes a nice value from -20 to 19 (higher means lower priority). What the action came to, a note or the server's refusal, stays at the top of the page until it is dismissed, also when the process has left the table by then. The actions are not offered for PID 1 or for a process whose start time is unknown. These controls act on one live process, require OS permissions, and reject a process whose start-qualified identity changed. Recordings remain read-only.

Memory is split into **RSS** (resident physical memory), **Compressed** (`CMPRS` in the terminal), and **Swap**, with separate sortable columns in both interfaces (`--sort compressed` or `--sort swap`). Linux reports each process's disk swap. macOS reports its compressed and swapped-out pages together in Compressed, in bytes before compression, and leaves per-process Swap unavailable (`–`); the host's swap bar still reports actual disk swap. Unsupported or unreadable measurements stay unavailable rather than becoming zero; read failures are exposed as `memoryError` in JSON and the memory cells' tooltips. macOS compressed memory is read using the system `top` command each tick.

A process is a memory hog when its RSS or compressed memory exceeds 25% of physical RAM, or its disk swap exceeds 25% of swap capacity. CPU and memory hogs stay pinned ahead of the selected sort for 120 seconds after their last excessive sample. Their groups and ancestor branches rise together, preserving the tree; otherwise hidden other-process hogs become visible automatically. Each resource expires independently, ongoing hogging renews its pin, and pins follow start-qualified process identities so a reused PID cannot inherit one. Recordings retain the expiry timestamps in each usage's `hogs` map, evaluated against the recorded sample time during playback.

`POST /api/top/action` accepts an `application/json` body such as `{"key":"123@1793000000","action":"terminate"}`, `{"key":"123@1793000000","action":"renice","nice":10}` or `{"key":"123@1793000000","action":"signal","signal":"SIGKILL"}`. `terminate` sends SIGTERM. `signal` sends the named `SIGHUP`, `SIGINT`, `SIGTERM` or `SIGKILL`. `renice` takes a `nice` from -20 to 19, and with `"lowerOnly":true` leaves alone a process whose nice value is already that high or higher. Use the key returned by the live processes endpoint. Success is 204; invalid input is 400, stale identity is 409, and OS permission failures are 403. Cross-origin browser requests are refused. PID 1 and the Telltale server itself cannot be targeted.

Each group also says where its process came from (`origin`):
- the owner, and the scope: `system` for root and the role accounts, `user` otherwise;
- the launchd job that started it, read from `launchctl print system` and `launchctl print gui/<uid>` (no root needed): `brew-service` for `homebrew.mxcl.<name>`, `app` for `application.<bundle id>`, `apple` for `com.apple.*`, `launchd` for any other job;
- `brew` for a program under brew's prefix, and `apple` for a daemon launchd started from `/System`, `/usr/libexec`, `/usr/sbin` or `/sbin`.

A brew service no rule matches becomes a `service` group of its own, so `postgresql@17` holds its backends. A program inside an app bundle in an `Applications` folder (`/Applications`, `/System/Applications`, `~/Applications` or a folder in one) that no rule matches joins its app's `app` group, under `applications` unless a tool started it, so every helper of an Electron app adds up in one place. The telltale reading the host is a `telltale` group of its own, with what it keeps running such as `nettop`. The processes no tool holds sit under `other` (the user's) and `system`, grouped by program. The kernel itself (`kernel_task`) is not a process `ps` lists, so its time shows as the host's kernel CPU share.

Nothing is kept unless you pass `--record`, which starts a host run with `process` on the host seam (also `telltale run process --seam host`). The screen derives complete group frames from startup grouping tags and numeric samples. On darwin, network bytes come from `nettop`, which uses more than a core however long its interval, so it runs only with `--net`; other platforms refuse `--net`. Files and receiving sockets have independent delta events. Established TCP connections are counted as unique remote endpoints per process, with inferred inbound, inferred outbound, or unknown direction.

The built-in rules (`pkg/tracing/groups/catalog.yaml`) cover claude, codex, cmux, captain, gavel, go test, vitest, playwright, agent-browser, lightpanda, chrome, vite, make, pnpm/npm and gopls. Rules in `./.telltale/groups.yaml`, else the global config dir's `groups.yaml`, or in the file `--catalog` names, go ahead of the built-in ones. A rule with a built-in rule's name replaces it, and `disabled: true` drops it. `skipAncestry: true` marks a runner whose published tasks claim their processes' groups by pid before ancestry does; the built-in gavel rule has it:

```yaml
groups:
  - name: acme-api          # a new rule, matched before the built-in ones
    kind: service           # agent, browser, test, build, tool, service or app
    target: positional      # what the group runs against: positional, session, or a flag such as --session
    match:                  # any one match; a match needs all of its fields
      - exec: [acme-api]    # globs over the program's base name
      - contains: ["/acme/bin/api.js"]
        exclude: [" --dry-run"]
  - name: gopls
    disabled: true
```

`telltale serve` serves live process groups and host usage at `GET /api/top?all=true&net=true`. On the web Top page (`/top`), use **Refresh interval** to select a period from 1s to 60s or pause polling. The server samples on demand and can lengthen the interval to keep collection below 1% of one CPU core over a rolling minute. The page shows the rolling overhead and surfaces any slowdown. The budget uses recent measurements and an unexpectedly expensive sample can exceed it. On macOS, compressed memory is available for processes the server has permission to inspect. Web network rates use counters for flows active at consecutive samples, so short-lived flows can be missed.

`GET /api/top/processes?name=<program>` returns the processes running a program, `?pid=<n>` a process and every process under it, and `?q=<text>` the processes whose name, command or pid holds the text. Both live endpoints return `polling.minimumIntervalMs`. ⌘K (Ctrl+K) anywhere in the web UI lists the pages and the JVM diagnostics tabs of each connected Java agent, and searches processes by name, command or pid, and trace runs by id, command, pid, status or capture kind.

The Top page's **Live** tab is a tree table of the groups under a strip of host tiles: CPU user and kernel, memory and swap as bars, then cores, idle CPU, disk IOPS and throughput, load and telltale's own overhead. A column header sorts by that column (`topSort`, `topDir`), agent, browser, test, build and service groups carry a kind badge, and a hog is marked on its row. A cell whose value is zero is left blank; one that was not measured shows `–`. The filter bar holds the text filter, **Group by**, kind, scope, **Show other processes** and **Network bytes** (`topQ`, `topGroupBy`, `topKind`, `topScope`, `topOther`, `topNet`), and stays in place when nothing matches. The **Recorded** tab replays a recorded `process` run tick by tick (`topTab=recorded`, `topRun`). An unknown value for a `top*` or `proc*` parameter that names a fixed choice, such as `topSort=memory`, is an error shown in place of the page with **Reload without the query string**, not a silent default.

A live group links to the page of its processes: `/top/<program>` and `/top/<pid>` show one program's or one process tree's processes, with gauges and their history, in a table sorted from its headers (`procSort`, `procDir`) and filtered by name, command, owner or origin (`procQ`). Selecting a row shows that process's context, environment, open files, sockets, ports and connections beside the table and keeps the selection in the URL as `procKey` (`<pid>@<start>`); `/top/<pid>` starts on its own process, and a selected process that has exited says so. `GET /api/top/facets?pid=<n>` reads a process the latest frame listed, and answers 404 for one it did not. It returns the process's context, masked environment and current descriptors. The page refreshes them at most every 5s. Recorded process views reconstruct resources from their added/removed events.

### Resource rules

Monitor groups continuously with CEL triggers such as `cores > 1`, `cpu > 25`, or `rss > 4 * 1024 * 1024 * 1024`. Hooks select targets with CEL and can renice, signal, interrupt a Captain/cmux session, or invoke an executable. `telltale serve --rules examples/rules.yaml` observes by default; `--enforce-rules` enables hooks. [Concurrency policies](examples/concurrency-rules.yaml) cover excessive agent-browser, Vitest, and Go build/test jobs across the host. See [resource rule configuration and commands](docs/rules.md).

The Top page includes Rules and Events tabs for conditions, escalation steps, live targets and hook results. The Events tab's filter bar accepts typed values for Rule, Group and Incident, and its time range sets only a start, kept in the URL as an absolute instant. A saved refresh interval, pause and manual refresh control apply across the monitoring views.

### Access Proxy

Give people, AI agents and CI jobs access to GitHub, clouds, clusters and APIs for a limited time. They ask for a role, and a proxy adds the credential to each request, so they never hold it.

```sh
telltale access login
telltale access request inspect-orders --access install --duration 20m --reason "Trace order 1042"
telltale access exec inspect-orders -- kubectl logs deployment/checkout -n orders
```

A command gets short-lived credentials for AWS, Kubernetes, GitHub, Google Cloud or anything that takes OpenID Connect tokens. For Anthropic, OpenAI, Cloudflare, MCP servers and other APIs, a gateway keeps the secret. The local proxy and passkeys are not available yet: see [what works today](docs/access-proxy/concepts.md#what-works-today).

An [AccessPolicy](docs/access-policies.md) says who can ask for a role, who approves it and how tools get access. See the [Access Proxy guide](docs/access-proxy/index.md), [field reference](docs/access-proxy/reference.md) and [Cedar and CEL reference](docs/access-proxy/rules.md).

The [examples](examples/access-proxy) cover every delivery mode and all ten upstreams. Check a policy before you merge it:

```sh
telltale access policies validate examples/access-proxy/modes.yaml
telltale access policies explain examples/access-proxy/modes.yaml
telltale access policies crd
```

The first two check local files, including Cedar rules and CEL transforms. The last prints the Kubernetes CustomResourceDefinition.

### Go API

The module root package starts, stops, lists and serves runs for other Go programs:

```go
dataDir, err := datadir.Cache() // github.com/flanksource/telltale/pkg/datadir, or a directory of your own
run, err := telltale.Start(ctx, telltale.StartOptions{
	DataDir: dataDir, Command: []string{"curl", "-sS", "https://example.com"},
	Traces:    []telltale.TraceSpec{{Kind: "http", Params: json.RawMessage(`{"target":{"seam":"proxy"}}`)}},
	TraceRoot: telltale.TraceRootCommand, // trace the command's own tree, in its own process group
})
result, err := run.Wait() // or run.Stop(), or telltale.Stop(telltale.StopOptions{DataDir: dataDir, RunID: run.ID()})

runs, err := telltale.List(telltale.ListOptions{DataDir: dataDir, Status: []telltale.Status{telltale.StatusFailed}, Limit: 10})

// Mount the routes above in your own server; Close stops the runs it started.
connections, err := telltale.OpenConnections() // or store.Open("your-app"), or store.New(layers...)
handler, err := telltale.NewHandler(telltale.HandlerOptions{DataDir: dataDir, Prefix: "/api/traces", Connections: connections})
mux.Handle("/api/traces", handler)
mux.Handle("/api/traces/", handler)
defer handler.Close()
```

`StartOptions.PID` attaches to a running process in place of `Command`, `Duration` stops a run, and `Every` sets how often checkpointed captures are read. `traces.Register` adds a trace kind to the catalog every run, the CLI and the start form read; its `Target` says whether the kind is pointed at by a command, observes a process tree, or records telltale itself. `telltale.StartSchema()` returns the start form's JSON schema and defaults, and `telltale.StartRequest.Options` turns a submitted form into `StartOptions`, refusing bad fields with a `*telltale.ValidationError`. The form renders with Clicky UI's `JsonSchemaForm`.

### Where telltale keeps its data

Telltale never stores anything relative to the working directory. Trace data lives under the data dir, `--data-dir` on every command that reads or records runs, by default `$XDG_CACHE_HOME/telltale` when `XDG_CACHE_HOME` is set, else the OS cache dir (`~/Library/Caches/telltale` on macOS, `~/.cache/telltale` on Linux):

| Path under the data dir | Holds |
| --- | --- |
| `traces/<run id>` | one store per command run; the newest 20 are kept |
| `otel/spans/records.sqlite` | the OTLP receiver's spans, read as the run `receiver` |
| `otel/receiver.lock` | the lock the writing receiver holds |
| `monitor/events.sqlite` | the rule event journal of `serve --rules` |
| `services/victoriametrics` | the managed VictoriaMetrics installation, state, configuration, and TSDB |
| `victoriametrics/targets` | the file discovery targets of running `prometheus` captures |

Config is read from the working directory's `.telltale`, then the global config dir, `$XDG_CONFIG_HOME/telltale` or `~/.config/telltale`; the first that has a file wins. That covers `groups.yaml` and the hub tokens in `agent-tokens/`. `telltale agents token create` writes to the global config dir. `telltale serve` prints every path it uses when it starts. Data under an older `./.telltale/traces`, `./.telltale/otel` or `./.telltale/monitor` is not read or migrated; delete it once it is no longer needed.

### Record store inventory

Open **Explore → Storage** or run `telltale storage` to see active writers, historical stores, and archived SQLite catalog copies. The inventory reports retained rows by kind, the size of each database with its WAL and shared-memory files, and rates averaged over up to five completed minutes.

```sh
telltale storage --format json
telltale storage history receiver:v6 --format json
```

Use the store ID from the inventory to open its history. The HTTP endpoints are `GET /api/v1/storage` and `GET /api/v1/storage/{storeId}/history`. History accepts `from` and `until` in RFC3339. It defaults to one hour ending at the current minute for active stores or at the last observed minute for historical stores.

Ingestion counts committed rows, and query activity counts each CLI invocation or HTTP request that reaches a validated record read once per store. Each SQLite store keeps ingestion buckets in its own database and query buckets beside it in `records.activity.sqlite` or `events.activity.sqlite`. History covers up to 30 days. **No data** means the metric has no observations for the period.

### Connections

Captures that reach another system name a connection, such as `connection://shop/orders`. Telltale reads connections from commons-db's file store (`connection/store`), which has three layers. A later layer overrides an earlier one's connection of the same namespace and name:

1. `~/.config/flanksource/connections`, shared by every Flanksource tool
2. `~/.config/telltale/connections`, telltale's own
3. `./.connections`, the working directory's

`$XDG_CONFIG_HOME` replaces `~/.config`. Each file is one typed mission-control `Connection` resource, the same YAML you would `kubectl apply`:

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

Credentials can be references (`valueFrom.secretKeyRef`, `configMapKeyRef`, `onePassword`), which are resolved when a capture connects. Keep connection files readable by you alone (`chmod 600`).

```sh
telltale connection list --type sql_server
telltale connection get orders
```

`GET /api/traces/connections?type=` lists the same connections over the API, without URLs or credentials.

The other Go packages are importable too:

| Package | Purpose |
|---|---|
| `pkg/tracing` and its kinds (`http`, `httpproxy`, `pgproxy`, `sql`, `process`, `groups`, `stacks`, `goprof`, `terminal`, `jfr`, `spans`, `sqlserver/*`), plus `query` (commons-db `tracing/query`, registered in `pkg/traces`) | Trace plugin framework and capture kinds |
| `pkg/definition` | The `TraceDefinition` resource: typed captures, static validation, compilation to a run, the file store and its HTTP routes |
| `pkg/traces` | Per-run trace store host |
| `pkg/traceserve` | Opens a trace store and serves its read, export and checkpoint routes |
| `pkg/proxy/{cloudflare,cedar,gateway}`, `cmd/gateway-worker`, `gateway` | Cloudflare API requests judged with Cedar, and the [Worker](gateway/README.md) that lets GitHub Actions deploy through it without a stored token ([guide](docs/cloudflare-gateway.md)) |
| `pkg/proxy/mcp`, `pkg/proxy/signin`, `pkg/proxy/transform`, `cmd/mcp-worker`, `cmd/transform-worker`, `gateway` | MCP servers opened to agents by `EgressPolicy`, with a Cedar action for each tool, CEL transforms, sign-in for people and secrets from 1Password, and the [Workers](gateway/MCP.md) that serve them |
| `pkg/access` | [AccessPolicy](docs/access-policies.md) validation, role summaries and grant decisions |
| `internal/accessoperator` | The [operator](gateway/ACCESS.md#use-the-operator) that runs access brokers from `AccessBroker` resources |
| `pkg/access/broker` | Grants of those roles: request, second factor, approval, renewal and revocation, with a record of each step, on SQLite or D1 |
| `pkg/access/broker/api` | The broker over HTTP, and its Go client |
| `cmd/access-worker`, `gateway` | The [Worker](gateway/ACCESS.md) that runs the broker and signs people in |
| `pkg/access/session` | A person's sign-in to a broker on their device: its key and tokens, in the macOS keychain or a private file |
| `pkg/access/credential` | What each type of target implements: which ways it supports, how its credential is made and how a command gets it |
| `pkg/access/aws`, `kubernetes`, `github`, `gcp`, `ai`, `cloudflare`, `mcp`, `http`, `oidc` | Those types. `pkg/access/kinds.go` lists them |
| `pkg/access/gateway`, `cmd/access-gateway-worker` | The gateway for roles whose secret stays there: it checks each request against the role and every level of rules |
| `pkg/access/issuer` | Tokens for who holds a grant, signed as an OpenID Connect issuer that clouds and clusters trust |
| `pkg/access/proof` | Proof that a request comes from the device that holds a key (DPoP) |
| `pkg/vault`, `cmd/telltale-vault`, `clients/apple` | [Secrets that several organizations share](docs/vault.md) and use without seeing them: split between devices and cloud vaults, checked by observers and recorded in cosigned ledgers |
| `pkg/proxy/{credproxy,kubeproxy,mcpproxy,proxylog}` | Credential-injecting egress proxy, Kubernetes and MCP reverse proxies, JSONL request log |
| `pkg/credentials` (file), `pkg/credentials/{agentcreds,credsync,apitoken}` | Provider keys on this machine, agent CLI logins, credential publishing, bearer tokens |

## Receive OpenTelemetry traces

Run `telltale serve --otlp --port 4318` to receive OTLP/HTTP at `/v1/traces` and OTLP/gRPC at `localhost:4317`. Open `/otel`, choose **Received** as the source, and search or inspect the waterfall; `telltale trace list` shows the receiver as a pseudo-run and `telltale records spans --run receiver` reads its spans. Ingestion runs continuously without arming, and received traces remain available after restart. See [receiver configuration and exporter examples](docs/otlp-receiver.md).

Use `telltale serve --self-trace` to trace Telltale's own HTTP requests to the local receiver. It enables the receiver automatically; open `/otel?source=records&run=receiver&service=telltale` to inspect request spans and metadata.

## Development with local Clicky UI

Go commands use the developer's local `go.work` when present; the Taskfile does not set `GOWORK`. CI explicitly selects the repository's `go.work.ci`, which includes the in-tree SDK modules and version-specific replacements needed for their unpublished `v0.0.0` requirements.

Install the sibling Clicky UI checkout's dependencies using its own setup instructions, then start Telltale:

```sh
make dev
```

This runs `telltale serve --dev`, starts Vite on a random available localhost port, and proxies `/api` and `/health` to Go. Open the Vite URL printed at startup for HMR. The Go URL also proxies frontend requests. Ctrl+C stops both servers. Go changes require restarting the command.

`--dev` resolves the sibling `../clicky-ui/packages/ui/src` directly, including public component entrypoints, styles, and theme configuration. It reports an error when the selected source checkout is missing. To use another Clicky UI worktree:

```sh
TELLTALE_CLICKY_UI_DIR=/path/to/clicky-ui task dev
```

Set `--ui-port` to use a fixed Vite port (the default, `0`, selects a random available port) and `--web-dir` when launching outside the repository root:

```sh
task dev -- --port 8180 --ui-port 5174
```

To install a binary built against the same local Clicky UI source (honouring `TELLTALE_CLICKY_UI_DIR`):

```sh
task install:symlinked
```

This development workspace links `@flanksource/clicky-ui` to `../clicky-ui/packages/ui` through the pnpm workspace override. Build the sibling package after changing its source, then build Telltale:

```sh
pnpm --dir ../clicky-ui --filter @flanksource/clicky-ui build
make build
```

Frontend tests share the app's React runtime with the linked package. Remove the local pnpm override and regenerate the lockfile before a published-dependency release. A plain source checkout compiles with an embed sentinel but cannot serve the production UI until `make build` has generated it.

## Checks and build output

```sh
make lint
make test
make clean
```

`task e2e` runs the proxies of the built program from Gavel fixtures: [`e2e/proxies`](e2e/proxies) has one for credentials, recorded HTTP, PostgreSQL and Kubernetes. They need curl, `psql` and `kubectl`, and download PostgreSQL and a Kubernetes API server the first time.

`make test` builds first, runs Ginkgo through Gavel, and runs Vitest unit and live API tests. The Go binary is written to `.bin/telltale`; frontend bundles go to `webapp/dist`. Both are ignored. `make binary` compiles existing assets without Node or pnpm. `VERSION=v0.0.1 make build` sets the binary version explicitly.

Vite 8 uses Rolldown for bundling. The app keeps the React runtime in a shared chunk, loads each page through a dynamic import, and retains automatic dependency and CSS splitting. HTML is revalidated; hashed assets use immutable caching.

## Releases

After main passes CI, a serialized release job checks out the exact verified source SHA, builds assets using locked published dependencies, and validates the release candidate. It creates one detached commit containing `webapp/dist`, the shaded Java agent JAR, and release-version module requirements and checksums. Main receives no generated asset commits.

```text
main:        A --- B --- C
                   \
                    release commit <- sdk/v0.0.1, v0.0.1
```

Versions start at `v0.0.1` and advance the patch version past stable versions already used by root or SDK tags. SDK module tags and the root tag point to the same release commit. Checksums are calculated from the tracked release tree before that commit is created, so the SDK tags can be pushed first and the root build can resolve them with `GOWORK=off` before the root tag is published. A retry reuses the release commit only when its parent matches the verified source and its changes are limited to assets and module files. Tags are never force-moved. Release preparation is covered by disposable Git-repository tests and is not a command to run in a developer checkout.

Then every download is built and started on its own system, and the release is installed with `go install`. Only after all of that is the GitHub release published, with the CLI (`checksums.txt`) and the Cloudflare gateway, the MCP gateway, the access broker and its gateway (`SHA256SUMS`).

Go refuses to install a command whose `go.mod` has `replace` directives. Release preparation removes the SDK's, and fails on any other.

## License

Copyright (c) 2026 Flanksource Inc. Telltale is under the [Business Source License 1.1](LICENSE): you may copy, change and share it, and use it for anything but production. Each version becomes Apache 2.0 four years after its release. Production use before then needs a commercial license from Flanksource.

The SDKs in `sdk/` are under [Apache 2.0](sdk/LICENSE), so an application that links them can run in production.
