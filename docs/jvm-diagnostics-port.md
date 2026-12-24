# JVM diagnostics

Telltale includes the generic diagnostic services ported from `oipa-cli` revision `c9e0ce0099d335543d9ef28bde5b9b111fe3842c`, under `com.flanksource.telltale.diag`. JMX, threads, metrics, logging, class browsing/decompilation, method instrumentation, compilation, redefinition and restoration use those implementations. Application settings, Spring/OIPA operations and rule-location interpretation belong in extensions.

## Build and install

`make build` creates the embedded agent at `pkg/agentinstall/java/assets/telltale-agent.jar` and three artifacts in `sdk/java/build/libs`: `telltale-diag.war`, `telltale-extension-api.jar` and `telltale-example-extension.jar`. Runtime classes target Java 8. CI tests Java 8, 11, 17, 21 and 25. The WAR uses `javax.servlet` and requires Servlet 3.1+ (for example, Tomcat 9).

Substitute a disposable application's PID and absolute target-host directories:

```bash
telltale agents install java --pid 1234 --directory /home/example/telltale/agent --service orders --allow-mutation --extensions-dir /home/example/telltale/extensions
telltale jvm catalog --agent 1234
telltale jvm jmx search --agent 1234 --pattern 'java.lang:*'
telltale jvm loaders --agent 1234
```

The [installer](java-agent.md) also supports Kubernetes and SSH; `--hub-url` and `--token-file` connect the remote agent to Telltale. Local agents use PID identities; hub IDs come from `/api/agents`. Read-only inspection works by default. Writes, invocations, scripts, logging/bytecode changes and extension changes require both installation-time and per-call `--allow-mutation`. Operations affect the whole JVM, including other applications sharing a container.

## Operations and captures

`GET /api/agents/{agent}/catalog` returns live operation names, schemas and mutation flags. `POST /api/agents/{agent}/call` accepts `operation`, `params` and `allowMutation`. Agent identity comes from the route. Existing API authentication and cross-origin protection apply.

### Web tabs

The Agents page links each Java agent to its diagnostics at `/jvm/{agent}/{tab}`, and ⌘K lists the same tabs for every connected Java agent. `/jvm/{agent}` opens the Dashboard, and a tab name the page does not have shows a link to it. The top bar holds a breadcrumb back to Agents and a switcher that lists the Java agents and keeps the current tab when another is chosen. Below it, a status line says whether runtime changes are enabled and whether instrumentation is attached, beside an **Arm capture** link to `/arm/{agent}`. While any class runs modified bytecode, a callout above the tabs gives the number of patched classes and links to Patches, whichever tab is open; it becomes a caution when a patch has no lease that would restore it. The Patches tab carries the same count.

| Tab (`/jvm/{agent}/…`) | Does | URL parameters |
| --- | --- | --- |
| `dashboard` | Live process, memory, garbage collection, pool and thread summary; see [JVM Top](jvm-top.md) | none |
| `threads` | Every live thread, grouped by name family, with CPU, state and lock contention, refreshed every five seconds until paused. Flags deadlocks, shows the selected thread's stack, and downloads a stack or the full dump. A stack frame links to its class in Classes | `thread`, `sort`, `states`, `q` |
| `heap` | Reads `jvm.heap.histogram` on request: the number of rows (100 by default), a class pattern, and a live-objects-only option that warns it forces a full GC | `classPattern` |
| `mbeans` | Browses the MBeans with a filter, reads live attributes, and writes attributes and invokes operations once **Allow MBean changes** is ticked. Links an MBean to Notifications to record its notifications | `q`, `mbean`, `view` |
| `classes` | Browses loaded classes by loader and filter, shows a class decompiled, jumps to a method, downloads the source or the `.class`, sends a method to Instrument, and patches the class as described below. Needs instrumentation | `class`, `loader`, `method`, `q`, `platform`, `line` |
| `logging` | Lists the `java.util.logging` loggers with a filter and changes a logger's level, or makes it inherit its parent's, once **Allow logger changes** is ticked | `q` |
| `expressions` | Evaluates OGNL expressions and Groovy scripts with presets, history and a choice of class loader, and shows the result as an object graph, once **Allow running code in this JVM** is ticked | `language` (`ognl` or `groovy`) |
| `instrument` | Arms a `jvm_trace` capture on up to eight methods and shows its events. Needs instrumentation | `recording`, and `target` once per method as `loader\|class#method`, or `class`, `method` and `loader` from a link |
| `traces` | Lists this JVM's `jvm_trace` recordings, the selected one's events, and the probes the JVM holds now | `recording`, `recordingFilter`, `recordingState`, `key` |
| `notifications` | Arms a `jvm_notifications` capture and lists this JVM's recordings, the selected one's events, and the JVM's active subscribers | `objectName`, `mbean`, `notificationTypes`, `recording`, `recordingFilter`, `recordingState` |
| `patches` | Lists every class that runs modified bytecode with the time left on its lease, and restores one, restores all or renews a lease once **Allow patch changes** is ticked. A class name opens it in Classes | none |
| `extensions` | Lists the loaded extensions with their version, status, operations, active calls and digest, and installs, replaces or unloads one once **Allow extension changes** is ticked | none |
| `snapshot` | Creates the [support bundle](jvm-snapshot.md), optionally with JFR profiling for up to five minutes and a heap histogram. It can be cancelled and ends in a download link | `snapshotJfr`, `snapshotDuration`, `snapshotHistogram` |
| `operations` | Runs any operation of the live catalog from a form generated from its schema. Extension operations appear only here | `op`, `opFilter`, `resultFilter`, and the operation's own `class`, `method`, `loader`, `objectName`, `query`, `pattern` and `key` |

Selecting a thread, an MBean, a class or its loader, an operation or a recording adds a browser-history entry, so Back returns to the previous selection. Filters, sort order and other refinements replace the current entry. Switching to another tab, or to another agent, starts it without a query string. Expression and script source is never written to the URL, only the language is. A consent box starts unticked each time its tab opens, and a notice replaces it while the agent has runtime changes disabled.

### When instrumentation attaches

Some operations load the instrumentation agent into a JVM that does not have it. Their Java handlers attach it through a helper JDK process whatever the operation's scope says, and most of them are read operations: `jvm.loaders`, `jvm.classes`, `jvm.classes.source`, `jvm.classes.bytecode`, `jvm.classes.compile`, `jvm.classes.patch`, `jvm.classes.instrument`, `jvm.classes.restore`, `jvm.classes.lease`, `jvm.classes.patches` and `jvm.telemetry` always, and `jvm.groovy.eval` and `jvm.ognl.eval` when they name a `loader`. Once `jvm.status` has reported that instrumentation is not attached, the web UI does not send any of them: the call fails in the browser with an error that names the operation. Classes, the Instrument form, the runtime probes pane of Traces and an always-attaching operation chosen in Operations show a "… needs instrumentation" notice in their place and ask the JVM for nothing. Its **Attach instrumentation** button is enabled only while the agent allows mutation and **Allow attaching instrumentation** is ticked, and attaches by reading the class loaders. Snapshot's collectors read class loaders and telemetry, so on such a JVM it warns that creating the bundle attaches instrumentation, also when the agent is configured read-only, and **Create support bundle** stays disabled until **Load the instrumentation agent into this JVM** is ticked. This protection is in the web UI only. The server does not enforce it and does not treat attaching as a mutation: any other client of `POST /api/agents/{agent}/call` still attaches the agent by sending one of these operations.

### Patch a class

In Classes, **Edit** opens the decompiled source in the editor and **Compile preview** compiles the draft with `jvm.classes.compile`, listing the compiler's messages against their lines. **Apply patch** is enabled only for a clean compile of the draft as it is now, with **Allow replacing class bytecode** ticked. It sends `jvm.classes.patch` with a restore lease of 2, 5 or 15 minutes (15 by default): the class is replaced directly, the agent restores the original bytecode when the lease ends, and until then the class is listed under Patches, where the lease can be renewed. **Restore original** puts the bytecode back at once. A group of loaders cannot be edited until the loader that defines the class is picked. **Record as capture** opens `/arm/{agent}/jvm_redefine` with the class, loader and selected method filled in, to make the replacement as a `jvm_redefine` capture run instead.

### Record methods and notifications

The Instrument, Traces and Notifications tabs use Clicky UI panels, workspace panes, tables and live event feeds. Instrument accepts up to eight class/method targets, concrete loader identities, watch/trace options, event limits, filters on which calls are kept and a capture duration. Method selectors accept a name, wildcard or a name with its JVM descriptor, such as `compute(J)D`. **Trace method** in Classes and the notifications link in MBeans seed the corresponding form. The selected recording and the recording filters persist in the URL; reloading the page reconnects to the selected server-owned recording. A running capture shows how long it has recorded and, in the browser that started it, when it ends. **Stop and restore** ends a method capture and restores instrumented bytecode; leaving a page does not stop it.

Traces keeps an agent-specific catalog beside runtime probe inspection. Notifications keeps the recording form, durable history, event stream and subscriber queue/drop counts together. The Records tab reuses the existing query browser, including the method call tree for JVM traces. Run responses and saved manifests carry each capture's target. Selector-based captures and older recordings without a target remain available through All runs instead of being attributed to a JVM by guesswork.

In Records / call tree, run a query and choose a call to load its parent invocation and nested calls independently of the query's filters and pagination. The viewer reads a fixed committed sequence for the selected thread and probe, with a 10,000-event limit per thread snapshot. Arguments, return values, exceptions, thread identity and measured counters remain available in the shared Clicky UI execution tree and object browser. Missing entries or closing events are marked incomplete; truncated and opaque values retain their explanations. Refresh invocation takes a new snapshot of a running capture.

Replacement Java source in Classes, and the source of an operation run from Operations, use Clicky UI's Monaco editor; the Expressions console is a plain text area that also loads a Groovy file. Compile preview shows compiler messages with line/column markers; editing the source invalidates approval to apply the previous compilation. Direct patches offer explicit 2-, 5- or 15-minute restore leases. Runtime-disabled mutations remain unavailable while drafts can still be edited. Instrument offers optional overload lookup alongside manual JVM selectors and retains recent methods; Expressions retains recent successful OGNL expressions and Groovy scripts in this browser, scoped to the agent.

### CLI commands

Operation families include `jvm.jmx.*`, `jvm.metrics`, `jvm.settings`, `jvm.resources`, `jvm.flags`, `jvm.threads*`, `jvm.logging.*`, `jvm.classes*`, `jvm.loaders`, `jvm.probes.*`, `jvm.ognl.eval`, `jvm.groovy.eval`, `jvm.heap.histogram` and `jvm.extensions.*`. `jvm.heap.histogram` (`telltale jvm heap histogram`) returns the heap's classes by retained bytes from `GC.class_histogram`: `top` rows (default 100), `classPattern` as a glob over class names, and `live` to count only reachable objects, which forces a full GC first. `jvm snapshot` collects several of these into one redacted support bundle; see [JVM support snapshot](jvm-snapshot.md).

Every built-in operation is a typed command, grouped by task:

| Command | Serves |
| --- | --- |
| `jvm decompile`, `jvm decompile bytecode` | `jvm.classes.source`, `jvm.classes.bytecode` |
| `jvm patch compile` / `apply` / `lease` / `restore` / `list` | `jvm.classes.compile` / `patch` / `lease` / `restore` / `patches` |
| `jvm watch` | a `jvm_trace` capture of arguments, return values and exceptions, without nested calls |
| `jvm trace` | a `jvm_trace` capture with nested calls and timings |
| `jvm trace instrument` / `probes` / `read` / `freeze` | `jvm.classes.instrument`, `jvm.probes.list` / `read` / `freeze` |
| `jvm profiler` | a `jvm_jfr` capture on the agent seam |
| `jvm classes`, `jvm loaders`, `jvm jmx …`, `jvm threads …`, `jvm heap histogram`, `jvm metrics`, `jvm settings`, `jvm resources`, `jvm flags`, `jvm logging …`, `jvm ognl eval`, `jvm groovy eval`, `jvm extensions …`, `jvm notifications list`, `jvm status`, `jvm catalog` | the operation of the same name |

```bash
telltale jvm decompile --agent 1234 --class example.Worker
telltale jvm patch compile --agent 1234 --class example.Worker --source-file Worker.java
telltale jvm patch apply --agent 1234 --allow-mutation --class example.Worker --source-file Worker.java --lease-seconds 300
telltale jvm patch list --agent 1234
telltale jvm patch restore --agent 1234 --allow-mutation --class example.Worker
telltale jvm watch --agent 1234 --allow-mutation --duration 10s --targets '[{"class":"example.Worker","method":"compute"}]'
telltale jvm trace --agent 1234 --allow-mutation --duration 10s --targets '[{"class":"example.Worker","method":"compute"}]'
telltale jvm profiler --agent 1234 --engine async-profiler --duration 30s
telltale jvm heap histogram --agent 1234 --top 20 --class-pattern 'com.example.*'
```

Every operation's result has a typed model in `pkg/tracing/jvm` and its subpackages (`jvmruntime`, `classes`, `jmx`, `agentops`). In a terminal, a status or an acknowledgement prints on one line, such as `mutations allowed · instrumentation on · 0 patches` or `✓ logger global → FINE`. Lists print as a table under a one-line heading. Decompiled source is syntax-highlighted, and thread dumps and stacks print one frame per line. `--format json` (or yaml, csv and the others) prints the same model as structured data. An operation without a model, such as an extension's through `jvm call`, prints its JSON indented. A result that reports a failure, such as a compile with errors, a patch that was not applied or an instrument that armed no method, prints its diagnostics and the command exits non-zero. A test fails when a built-in operation in the catalog has no model.

`watch`, `trace` and `profiler` are the `jvm_trace` and `jvm_jfr` kinds with preset defaults. They record under the base kind, so the existing views read them. They take every flag of `telltale run jvm_trace|jvm_jfr`, which remain the generic forms, and their flags override the presets (`jvm trace --calls=false`). OpenAPI documents their typed inputs.

With `--follow`, the method events are folded into calls and printed one line per call when it exits: the time, the thread, the call with its arguments, the return value or exception, and the duration. `jvm trace` prints the calls nested inside each call as a tree under its line. When the run ends, a line per stream totals the calls, how many threw, the slowest, and any events the agent dropped. The run summary follows, with one line per capture and the `telltale records` command that reads it back. `telltale trace replay <run-id>` prints a recorded run the same way, and `--format ndjson` keeps the raw events.

```text
02:16:16.761 main Idle.work(103328) → 464967 1.4ms
02:16:16.761 main ├─ Idle.step 1.2ms
02:16:16.762 main └─ Idle.step 138µs
jvm_trace · 5 calls · slowest Idle.work 1.4ms
Run host20261116T001616Z · 1.1s
  jvm_trace · agent 88158 · 35 records · telltale records jvm_trace --run host20261116T001616Z
```

### Start captures over HTTP

Over HTTP, start the same capture with `POST /api/traces`, which records into the server's own data dir. Each capture goes under `traces` by kind, with `"enabled": true` (or an array of such objects to arm a kind more than once, each element its own capture); on the agent seam no `pid` or command is needed. For example: `{"duration":"10s","traces":{"jvm_trace":{"enabled":true,"target":{"seam":"agent","agent":"1234","allowMutation":true},"targets":[{"class":"example.Worker","method":"compute"}],"calls":true}}}`.

### Command parameters

Each parameter is a flag (`objectName` is `--object-name`). Open-ended values such as `jvm.jmx.write`'s `--value` or `jvm.jmx.invoke`'s `--args` take JSON. An empty `--level` for `jvm.logging.set` sends `null`, which inherits the parent's level. Source parameters also accept `--source-file`, and `jvm.extensions.install`/`replace` take `--jar-file`. These file flags read the local filesystem, so a request that arrives over HTTP must send the content inline. Mutating operations add `--allow-mutation`. The same commands appear in `/api/openapi.json` under `/api/v1/jvm/…` with typed inputs. `jvm call --operation <name> --params '{…}'` remains for operations only the live catalog knows, such as extension operations.

The commands come from the definitions. Each operation declares its command in `DiagnosticSchemas`, and each kind preset is a `Commands` entry on the kind's `traces.Registration`. Go reads operations from `internal/jvm/catalog.json`, a snapshot of the Java registry's `Diagnostics.catalog()`. After changing an operation, its command or its schema in `Diagnostics`/`DiagnosticSchemas`, regenerate the snapshot with `task generate`, or with `./sdk/java/gradlew -p sdk/java jvmCatalog`. `CatalogSnapshotTest` fails while the snapshot is stale. `jvm.classes.source` returns source, descriptors and line mappings. `jvm.classes.bytecode` returns base64 class bytes. `jvm.classes.compile` previews compilation without applying bytecode.

Instrumented classes are armed by retransformation through a retransform-capable transformer, so a later retransformation of the class by another agent (an APM agent, Arthas) or by a bytecode read re-applies every probe still armed on it instead of dropping them.

### Capture kinds

Captures share the existing run API, definitions, checkpoints and record stores:

| Kind | Purpose | Parameters |
| --- | --- | --- |
| `jvm_jfr` | JFR or async-profiler | Existing engine/event/settings options |
| `jvm_trace` | Watch values or trace nested calls | One to eight `targets` with `class`, `method`, optional `loader`; `args`, `return`, `exception`, `calls`, `platform`, `events`, `expand`, `arg-chars`, `gc`, `alloc` |
| `jvm_redefine` | Replacement source for a capture | `class`, optional `method`/`loader`, `source`, optional `classpath` |
| `jvm_notifications` | JMX notifications and decoded GC | `mbean` name/pattern, optional `types` prefixes and `capacity` (default 500, maximum 50,000) |
| `jvm_ognl` | Periodic expression samples | `expression`, optional `loader`, `intervalMs` (default 1,000, minimum 100) |

`jvm_redefine` requires a verifiable local `CodeSource` class artifact matching the selected runtime logical method after Telltale hooks are excluded, or an exact previously coordinated Telltale source body. Unverifiable origins and uncoordinated foreign bytecode changes to that method are rejected before mutation, with the class and descriptor in the error; opaque advice stays intact. Stopping a source capture preserves generic method traces, and stopping a trace preserves source edits. Manual class restoration and lease expiry still clear all coordinated edits and method probes for that class.

```bash
telltale jvm trace --agent 1234 --allow-mutation --duration 10s --targets '[{"class":"example.Worker","method":"compute"}]'
telltale run jvm_notifications --agent 1234 --duration 10s --mbean 'java.lang:type=GarbageCollector,*'
telltale run jvm_ognl --agent 1234 --allow-mutation --duration 5s --expression '@java.lang.Runtime@getRuntime().freeMemory()'
```

Method captures stream events and restore bytecode on stop, deadline, disconnect or event-budget completion. They renew a 120-second JVM-owned lease every 30 seconds; the JVM reaper restores abandoned leased patches. Direct patches expose lease controls through `jvm.classes.lease` and restore through `jvm.classes.restore`; inspect them with `jvm.classes.patches`. Ambiguous write targets require a real loader hash; grouped loaders are browsing filters. Dropped events remain visible in stored records.

## One-shot Groovy

```bash
telltale jvm groovy eval --agent 1234 --allow-mutation --source 'println args.name; return 3 + 4' --args '{"name":"example"}'
telltale jvm groovy eval --agent 1234 --allow-mutation --source-file sdk/java/examples/inspect.groovy --args '{"name":"orders"}' --timeout-seconds 30
```

`--loader` selects an application loader hash from `jvm.loaders`; omitting it selects the system loader. Bindings are `args` (JSON object), `application` (selected loader), `jmx`, `extensions`, `out` and `err`. Every execution isolates and closes its Groovy loader. Scalars return as `value`; other results use bounded object graphs. Standard output/error each have a 1 MiB limit. Errors propagate to the caller. Deadlines and cancellation are cooperative and cannot forcibly stop blocking application methods. Scripts and extensions are trusted operator code, not a sandbox.

## Hot extensions

```bash
telltale jvm extensions install --jar-file sdk/java/build/libs/telltale-example-extension.jar --agent 1234 --allow-mutation
telltale jvm call --agent 1234 --operation extension.example.greet --params '{"name":"operator"}'
telltale jvm extensions replace --jar-file sdk/java/build/libs/telltale-example-extension.jar --agent 1234 --allow-mutation
telltale jvm extensions list --agent 1234
telltale jvm extensions unload --id example --agent 1234 --allow-mutation
```

Each JAR has exactly one `DiagnosticExtension` provider listed in `META-INF/services/com.flanksource.telltale.DiagnosticExtension`. Compile against `telltale-extension-api.jar`; runnable source and a service descriptor live in `sdk/java/examples`. API version 1 defines ID, version, startup and cleanup. `OperationSpec` supplies operation schemas, title, description, mutation flag and handler. Names must start with `extension.<id>.`. Handlers return JSON-compatible JDK values. Child-first loaders isolate bundled dependencies while retaining one shared SPI identity.

`ExtensionContext.bindings` supplies application-loader-specific Groovy values under `extensions.<id>`. `mbeans()` exposes the MBean server. Register owned listeners/executors/resources using `own(AutoCloseable)`; unload closes them in reverse order. Failed cleanup remains visible as a failed extension and disables its operations. Cleanup must support retry after partial failure.

Installation verifies SHA-256 and stores immutable digest-named JARs under the absolute `extensionsDir`. An atomic `active.properties` manifest restores activation after JVM restart; cached JARs remain after unload. Uploads are limited to 16 MiB. Replace/unload refuse during active operation calls or Groovy executions. Catalog refresh exposes changes without restarting the agent, WAR or Telltale server.

## Standalone WAR

A `Deployer` (below) hot-deploys the WAR with its configuration embedded as `WEB-INF/telltale-diag.properties`. To deploy it by hand instead, configure an absolute properties file using the servlet/context `configFile` parameter or `-Dtelltale.diag.config=/etc/telltale/diagnostics.properties`; an embedded and an external configuration together are an error. Start from `sdk/java/examples/diagnostics.properties`:

- `issuer` and `audience`: the `iss` and `aud` every token must carry. The audience is the target id.
- `jwks` (inline JWKS JSON) or `jwksFile` (an absolute path), and/or `jwksUrl`: the issuer's public keys. On an unknown `kid` the WAR re-reads `jwksUrl`, at most once every 30 seconds, so a key rotation needs no redeploy.
- `runtimeDir` stores the extracted runtime, `extensionsDir` enables extensions and `allowMutation=true` allows writes.
- `configDigest` is echoed by `/health` so a deployer can tell whether the WAR it finds has its provision.

There is no shared token: the WAR holds only public keys, and `tokenFile` fails initialization. Unknown keys fail initialization too.

Every execution request carries `X-Telltale-Authorization: Bearer <jwt>`. The Kubernetes apiserver deletes `Authorization` from every request it proxies (`pods/proxy`, `services/proxy`), so the token never relies on it, and it is never a query parameter. A direct connection may send `Authorization` instead; both present with different values is a 400. The token is an RS256 JWT with `kid`, `iss`, `aud`, `sub`, `exp` (60 seconds leeway) and a space-separated `scope`. RS256 is used because the agent runs on Java 8, which has no Ed25519. The WAR verifies each call and fails closed: a missing, malformed, wrongly signed, wrong-audience or expired token is 401, and a token without the route's scope is 403. Scopes are one table in the agent. Every catalog operation and `/hello` probe names its scope, and minters ask for exactly that:

| Scope | Grants |
| --- | --- |
| `jvm:read` | `/hello`, `/catalog` and every read-only operation |
| `jvm:trace` | `jvm_trace`, `jvm_jfr` and `jvm_notifications` captures, `jvm.probes.freeze` |
| `jvm:instrument` | `jvm_redefine`, `jvm.classes.patch/instrument/restore/lease`, extension install/replace/unload |
| `jvm:eval` | `jvm.groovy.eval`, `jvm.ognl.eval`, `jvm_ognl` captures |
| `jvm:write` | `jvm.jmx.write/invoke`, `jvm.logging.set`, mutating extension operations |

Routes:

- `GET /health` needs no token. It answers `{status, apiVersion, configDigest}`.
- `GET /hello` gives the agent API, probes and catalog. `GET /catalog` gives the catalog alone.
- `POST /call` takes `{operation, params, allowMutation}`.
- `POST /captures` takes `{kind, params, allowMutation}` and answers `{id, streaming, contentType, fileName}`.
- `POST /captures/{id}` reads the capture so far and sets `X-Telltale-Complete`. `POST /captures/{id}/renew` extends its lease (204). `DELETE /captures/{id}` finishes it and returns the last reading.

Capture IDs belong to the WAR deployment; unloading it closes its captures, while agent captures stay independent.

The agent API version is `1`. A WAR that finds an older runtime already loaded in the JVM stays deployed, but answers `/health` with 503 `outdated` and refuses every other route. Restart the JVM to replace the runtime.

The first adapter creates the JVM-wide `com.flanksource.telltale:type=Diagnostics` MBean in a loader outside the servlet application. Other adapters share it through JDK types. Mutation/extension-directory configuration must agree. Original bytes, probe buffers, leases and extensions survive servlet redeployment. Restart the JVM to replace this shared runtime version. Instrumentation attaches lazily when required: use a full JDK in `java.home`/`JAVA_HOME`, or `-Dtelltale.diag.jdk-home` to select a matching JDK. Attach restrictions are reported as errors.

## Deployers

A `Deployer` (`crds/telltale.flanksource.com_deployers.yaml`, Go package `pkg/deploy`) puts the agent into the JVMs a selector picks and owns their auth. Executions never install anything. They reach a deployed target with a short-lived token the deployer's issuer minted. `examples/deployers/orders.yaml` shows both kinds.

- **`spec.selector`** has `kind`, `namespace`, `name` or `labels`, and `container`.
  - `kind` is `Deployment`, `StatefulSet` or `Pod`. `labels` match the workloads of that kind, and the targets are the running pods the workloads' own pod selectors match.
  - `name` selects the one workload (or pod) of that kind instead, which is what the web wizard's workload picker sends. A Helm-managed Deployment often carries only release labels, so naming it is the way to reach exactly its pods. A selector with both `name` and `labels` is refused.
  - `container` is the JVM container. A selector that matches no running pods, or names a container a pod lacks, is an error.
  - Each target is named `deployer/<deployer>/<namespace>/<pod>`. That name is the audience of its tokens.
- **`spec.javaContainer`** is keyed by `kind`, and each kind is a registry entry (`deploy.RegisterJavaContainer`) that validates its own fields.
  - **`tomcat`** embeds commons-db `HTTPConnection` as the Tomcat manager login: `connection`, `username`/`password`, `bearer`, `oauth` and `tls`.
    - `url` is a Go template rendered per target to the Tomcat base URL. It binds `.Pod.Name`, `.Pod.Namespace`, `.Pod.Labels`, `.Pod.IP`, `.Container` and `.Port "<name>"`. A binding the target lacks is an error, never `<no value>`.
    - The rendered URL goes through commons-db `ResolveConnectionURL` (`proxy://`, `portforward://`, `svc://`, `http(s)://`).
    - `url` is what the deploy uses: the manager upload and the `/health` probe. The deployer uploads a per-target `telltale-diag.war` to `<url><managerPath>/text/deploy?path=<contextPath>&update=true`. `managerPath` defaults to `/manager` and `contextPath` to `/telltale-diag`; `runtimeDir` is required.
    - The manager login needs its `Authorization` header, which the apiserver deletes from proxied requests. So `url` is a `portforward://<pod>.<namespace>:<port>?kind=pod` or a direct `http(s)://` URL. A `proxy://` URL, or a literal apiserver `.../pods|services/<name>/proxy` URL, is refused when the deployer is decoded.
    - `executionUrl` (optional, default `url`) is the base executions use, with `contextPath` appended ahead of any query. It may be `proxy://<pod>.<namespace>:<port>?kind=pod`, because the token travels in `X-Telltale-Authorization`. Executions use the connection's TLS and no manager login. The commons-db connection transport adds the apiserver's own credentials to proxy URLs.
  - **`attach`** copies the agent jar with `kubectl exec` and attaches it to `pid`. It starts the agent's HTTP listener on `bind`:`port`, which serves the same routes and verification as the WAR. `url` is the listener's URL template.
  - **`javaagent`** is registered but not implemented yet. A deployer naming it fails with that message.
- **`spec.auth.issuer`** names the connection whose `signingKey` named secret (an RSA PEM key) signs tokens. Its reference is the tokens' `iss`.
  - Agents are provisioned with the public JWKS only.
  - `spec.auth.jwksUrl` names where the issuer runtime serves its JWKS (`auth.Issuer` is an `http.Handler`), so a rotated key is picked up on its first unknown `kid`.

Deploying is idempotent. The deployer reads each target's `/health`, and a target already running agent API `1` with the same provision digest is left alone. A different provision is redeployed with `tomcat`. An attached runtime is replaced only when `--upgrade` is given.

### Upgrade an attached runtime

After building and installing the new CLI, stop the target's captures and restore its bytecode patches, then deploy with `--upgrade`:

```bash
telltale jvm deploy --upgrade --file "$HOME/.config/telltale/deployers/api.yaml"
telltale agents install java --upgrade --pid 1234 --directory /home/example/telltale/agent --service orders --allow-mutation --extensions-dir /home/example/telltale/extensions
```

The launcher loads the replacement artifact in an isolated classloader, validates it, and waits up to ten seconds for diagnostic calls to finish. Active captures or patches refuse the upgrade before the running runtime is stopped. An idle runtime releases its transports, observer and patch transformers, and extension resources before the replacement starts. Clients reconnect to the new runtime; the application PID and JVM source identity stay the same. If activation fails, the launcher attempts to restore the previous artifact and configuration and reports whether recovery succeeded.

The attached listener's `/health` reports `runtimeVersion`, `upgradeApiVersion` and the configured `artifactSHA256`; `/hello` also reports the runtime's `sdkVersion`. The same `upgrade` boolean is available through both deployment RPC routes. `--upgrade --dry-run` previews the selected targets without replacing anything. This flag applies to `attach` deployers and single-PID attachments.

An agent installed before the upgrade-capable launcher requires one JVM restart to adopt it. Later runtime upgrades can change class structure without restarting the application. The small system-loader probe bridge remains versioned separately: a replacement requiring an incompatible bridge API is rejected before shutdown and requires a JVM restart.

Each target reports `{target, namespace, pod, container, state, agentAPIVersion, endpoint, error}`, where `state` is `deployed`, `outdated` or `failed`. `outdated` means the JVM still runs another agent API after the deploy; restart the JVM to replace it.

`deploy.Connect` dials each deployed target over direct HTTP (`agentclient.DialHTTP`) into an agent registry. The agent ID is the target id, and its resource carries `telltale.deployer`, `telltale.target.id`, `k8s.namespace.name`, `k8s.pod.name` and `k8s.container.name`. Captures then name the target (`target.agent: <target id>`) or select it (`target.selector: {telltale.deployer: orders}`), never a URL.

Arm, checkpoint, renew, disarm and calls run through the same `agentclient.Agent` and `seam.AgentSeam` as hub agents:

- Each request carries a token for the scope the agent's `/hello` names.
- Streaming captures are read every 250 ms and renewed every 30 seconds.
- A capture ends complete when the agent sets `X-Telltale-Complete`.

For Kubernetes attachment, omit `pid` to scan `/proc/<pid>/exe`. Exactly one executable ending in `/bin/java` must be visible; multiple JVMs require an explicit PID. The installer reads the selected process's start time from `/proc/<pid>/stat` and derives its Java home from `/proc/<pid>/exe`, including Java 8's `jre/bin/java` layout. Discovery needs `sh` and `readlink`, with no `ps`, `jps`, or configured `JAVA_HOME`. SSH and local attachment require an explicit PID.

On Linux, the installer inspects the runtime's `release` metadata and Attach API before staging the agent. If the runtime is a JRE, it uses `deps` to download and checksum-verify a matching major-version JDK for the target architecture, caches it on the Telltale host, and copies it through the exec transport into `<directory>/jdk-<major>-<architecture>`. The transfer preserves symlinks and executable permissions, validates the copied JDK, and publishes it only after a successful transfer. Later attaches reuse the copied JDK. Pod recreation removes these temporary files; a later deployment provisions them again from the host cache. The target container needs no downloader. `--java-home` selects an explicit full JDK and is rejected if it lacks the Attach API.

### From the CLI

On Linux, a JRE without the Attach API triggers automatic JDK provisioning. Telltale reads the Java major from the runtime's `release` file, uses `deps` to download and verify a JDK for the target OS and architecture, then copies it into a version-family directory under `--directory` (for example, `/tmp/telltale/jdk-8-amd64`). The copy preserves executable permissions and symlinks, validates the Attach API, and publishes the directory only after transfer succeeds. Later installations reuse that JDK without downloading or copying it again. A new pod provisions its own copy. The helper runs from that JDK with Java option environment variables removed; the application JVM keeps running. An explicit `--java-home` is honored and must contain the Attach API.

`telltale jvm deploy` and `telltale agents install java` are one command with the same flags: either name deploys a Deployer or attaches to a single PID. Which inputs you give picks the mode, and a flag the chosen mode would ignore is refused rather than dropped:

| Inputs | Mode |
|---|---|
| `-f <deployer.yaml>` or `--deployer '<yaml or json>'` (at most one) | Deploy that Deployer. |
| a `[kind/]name` target, or `--issuer connection://<ns>/<name>` | Deploy a Deployer built from the flags (below). |
| neither | Attach to one `--pid` at a `local`, `ssh` or `kubernetes` `--destination`, verified by local discovery or by a hub (`--hub-url`, `--token-file`). See [Install the Java agent](java-agent.md). |

A Deployer is deployed with your kubeconfig and the connections telltale reads, which must define the `spec.auth.issuer` connection and its `signingKey`. `--kubeconfig <file>` and `--context <name>` choose the cluster; the API client, the `kubectl exec` that attaches the agent and every port-forward use it. The command prints each target's state and keeps the deployer with that status in the global config dir (`deployers/<name>.yaml`), even when some targets fail, so the deployed ones stay reachable. The kept deployer records the kubeconfig and context as `telltale.flanksource.com/kubeconfig` and `telltale.flanksource.com/kubecontext` annotations, so a later `--agent deployer/…` reconnects to the same cluster whatever the current context is. Run it again after pods are replaced; it is idempotent. `telltale jvm deployers` lists the kept targets (`--format json` prints them as JSON records). `--dry-run` resolves the selector and prints each pod it picks with state `selected`, without an issuer, without installing anything and without keeping the deployer. In single-attach mode `--dry-run` previews the artifact and its path instead.

A Deployer built from flags is one `attach` container per selected pod. Everything but the target defaults:

| Part | Flags | Default |
|---|---|---|
| Pods | a target: `sts/<name>`, `deploy/<name>`, `pod/<name>` (or the long and plural forms), or a bare pod name. Without one, `--pod <name>`, or `--kind Deployment\|StatefulSet\|Pod` with `--workload <name>` or `--labels k=v,…` | — |
| Namespace | `--namespace` | the kubeconfig context's namespace |
| Container | `--container` | the pod's only container; a pod running several is refused with their names |
| JVM | `--pid`, `--directory` | discover the only Java process from `/proc`, `/tmp/telltale` |
| Identity | `--service`, `--name` | the target's name; `--name` defaults to `--service` and names the deployer in its target ids |
| Listener | `--bind`, `--port`, `--url` | `127.0.0.1` (reachable only through a port-forward), `7070`, `portforward://{{.Pod.Name}}.{{.Pod.Namespace}}:<port>?kind=pod` |
| Auth | `--issuer`, `--jwks-url`, `--jwks-mode read\|publish` with `--jwks-kind ConfigMap\|Secret`, `--jwks-name`, `--jwks-key` | `connection://telltale/issuer`; agents get the issuer's own JWKS inline |

`--java-home`, `--extensions-dir` and `--allow-mutation` apply as for a single attach. The `tomcat` kind is deployed from a Deployer document.

On first use the default issuer is created as `<config>/flanksource/connections/issuer.yaml`, the connections every Flanksource tool shares: namespace `telltale`, name `issuer`, a new 3072-bit RSA key as its `signingKey` secret, readable only by you. The command says so on stderr. An existing issuer, in any connection layer, keeps its key, so agents deployed with it stay valid. A dry run never creates it. `go run ./hack/signing-connection <name> <dir>` writes another issuer the same way.

```bash
telltale agents install java --namespace shop sts/orders          # every running pod of StatefulSet orders
telltale jvm deploy orders-0 --dry-run                            # the pods it would select, nothing installed
telltale jvm snapshot --agent deployer/orders/shop/orders-0
```

Over the API, `telltale serve` exposes the same command as `POST /api/v1/jvm/deploy` and `POST /api/v1/agents/install/java`, with the same inputs, executed on the server with its kubeconfig and connections. Send the document as `deployer`; `file` is refused over HTTP because it would read the server's filesystem. For example, `{"deployer":"apiVersion: telltale.flanksource.com/v1alpha1\nkind: Deployer\n...","dry-run":true}` answers the selected targets as `[{"target":"deployer/orders/shop/orders-0","namespace":"shop","pod":"orders-0","container":"app","state":"selected"}]`. Without `dry-run` it deploys and keeps the deployer as the CLI does, and `/api/v1/jvm/deployers` lists the kept targets as the same records.

Every `jvm` command and capture then names a target by its id, or by a short name. `--agent` takes the agent's id, its service, the last part of its id, its pid, a deployed target's deployer or pod, or a unique prefix of any of these. An exact name wins over prefixes. Leave `--agent` out when only one agent can serve the command: the one connected Java agent, the one connected agent offering the capture's probe, or the one deployed target. A name that matches several agents, or an omitted one with several to choose from, is refused with the candidates listed. The web wizard likewise arms a new agent capture on the only agent that can run it.

```bash
telltale jvm metrics --agent checkout        # the deployer's one target
telltale jvm metrics --agent checkout-7d     # a pod-name prefix
telltale jvm metrics                         # the only Java agent there is
```

A deploy confirms each target's health for up to 30 seconds and resolves the target's URL again on every attempt. A port-forward opened before the attached listener came up is torn down by its first refused connection, and resolving opens a new one, so a first deploy reports `deployed` once the agent answers.

By id:

```bash
telltale jvm deploy -f examples/deployers/orders.yaml
telltale jvm deployers
telltale jvm metrics --agent deployer/orders-batch/orders/orders-batch-7d9f-abcde
telltale jvm watch --agent deployer/orders-batch/orders/orders-batch-7d9f-abcde --allow-mutation --duration 10s --targets '[{"class":"example.Worker","method":"compute"}]'
```

The first use of a target id in a process loads its deployer, builds the issuer from the connection, resolves the target's endpoint (opening its port-forward) and connects. Each request then carries a token minted for that target, the scope of the operation or capture, and the subject `<user>@<host>`. Only `deployer/…` ids reach a cluster, so local agent lookups never depend on it. A server started with `telltale serve` resolves the same ids for `/api/v1/jvm/…` and `POST /api/traces`.

## Verification

For an interactive local demo, first run `make build`, then:

```bash
gavel fixtures examples/jvm-diagnostics.fixture.yaml --ui --addr 127.0.0.1
```

The fixture builds a disposable Spring application with embedded Tomcat, H2 and Artemis using the pinned dependencies in Gradle's `jvmDemo` task. It starts a local Telltale OTLP receiver, warms the application's clients and existing OpenTelemetry exporter, then attaches Telltale without restarting the JVM. A full JDK 17+ (`java`, `javac`, `jcmd`), Go, curl and the built `.bin/telltale` must be available. Use a Gavel build that includes `kind: telltale` and form steps. All listeners bind to loopback on allocated ports; no external application or database is required.

Native capture steps retain the Groovy, method tracing, compile preview, managed redefinition, OGNL and original-byte restoration checks. Protocol checks exercise incoming Spring MVC requests, outgoing RestTemplate/WebClient calls, JDBC/R2DBC statements and Spring JMS sending/listening. Deterministic held operations verify successive HTTP/SQL Top snapshots retain their operation IDs while elapsed time increases. Releasing the operations verifies the schema-v2 Profiles control sample clears the Top rows. Mirrored spans are compared with normal OTLP exporter delivery.

After verification, periodic traffic keeps the captures active. The final Exit form shows the diagnostics, capture and workload URLs and waits while you explore. Submit Exit or cancel to stop the owned captures, JVM and server. Captures, native snapshot evidence and agent artifacts remain in the unique `.tmp/jvm-demo/run.*` directory. Without `--ui`, run from a terminal to answer the same final form there. To run the same checks and clean up immediately, use:

```bash
gavel fixtures examples/jvm-diagnostics.fixture.yaml --param interactive=false
```

Java tests cover the copied services, real extension JAR lifecycle, isolated Groovy and embedded Tomcat WAR reload. The disposable-JVM installer integration checks packaged calls, trace budget completion, deadlines, method replacement/restoration and JFR decoding. API specs check live catalog changes, script integer precision and extension install/replace/unload over HTTP. UI tests check mutation consent and result conversion. Work is tracked by Gavel TODO `821b9a83-f816-4e6b-8b3d-c96ce5751f57`.
