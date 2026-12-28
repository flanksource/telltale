---
description: Attach the Telltale agent to a running JVM on this machine, over SSH, or in Kubernetes, and check that it works.
---

# Install the Java agent

Attach Telltale's [agent](/concepts/agents) to a running Java virtual machine (JVM) to record it, inspect it, or change it. This page covers one JVM on this machine, over SSH, or in Kubernetes. For a first try, follow [Find a slow method in a JVM](/tutorials/diagnose-jvm). To manage the agents of a whole workload, use a [Deployer](jvm-diagnostics-port.md#deployers). [Profiling a local JVM](traces/jvm_jfr.mdx#local-jvm) works without the agent.

## Local JVM

The Java agent supports Java 8 and later. Recording a [JFR profile](/traces/jvm_jfr) on Java 8 needs an update that includes Java Flight Recorder (JFR). The agent bundles async-profiler libraries for Linux x64/arm64 and macOS. Native profiling needs the platform permissions required by the selected event. The installer uses a JDK with Attach API; for Java 8, set `--java-home` to the target-compatible JDK so its `tools.jar` is included. Dynamic attachment must be enabled and the installer must have permission to attach to the target JVM.

**Without `--allow-mutation`, callers can already record the application's HTTP, SQL, messages, and spans, with their content.** They can also read threads, memory, classes, and logging settings. Tracing methods, evaluating expressions, and changing classes, log levels, or JMX need `--allow-mutation` here, and again on each command. See [What an agent can change](/concepts/agents#what-an-agent-can-change).

```sh
telltale agents install java --pid 1234 --directory /home/example/.local/share/telltale --java-home /opt/jdk --service orders
telltale run jvm_jfr --seam agent --pid 1234 --duration 30s --every 10s
```

Installation stages a versioned artifact under the chosen absolute directory, verifies its SHA-256 on the destination, rechecks process identity, and invokes the Java Attach helper. Local discovery files and staged credentials are private. Repeating a compatible local install reuses the authenticated agent. Add `--upgrade` to replace an idle attached runtime without restarting its JVM; stop captures and restore patches first. Agents installed before the upgrade-capable launcher need one JVM restart to adopt it. `--dry-run` returns the destination and artifact hash without copying or attaching. See [runtime upgrades](jvm-diagnostics-port.md#upgrade-an-attached-runtime).

## Remote JVM

Remote agents dial out to a Telltale server. Create an agent-scope token as the user that runs the hub (it is minted into the global config dir, `~/.config/telltale/agent-tokens`), save the printed value in a private file, and give that file to the installer with `--token-file`. The token value is never a command argument. The hub URL must use HTTP or HTTPS and be reachable both from the target JVM and the installer. Use HTTPS outside a trusted development network. If the hub protects its agent-list API, provide an API-scope token through `TELLTALE_API_TOKEN` to verify readiness.

```sh
telltale agents token create java-runtime --scope agent
telltale serve --host 0.0.0.0 --port 8080 --data-dir /srv/telltale
telltale agents install java --destination ssh --host app-host --pid 1234 --directory /opt/telltale --java-home /opt/jdk --hub-url https://telltale.example.com --token-file /home/example/.config/telltale/java-token --service orders
telltale agents install java --destination kubernetes --context development --namespace shop --pod orders-0 --container java --pid 1 --directory /opt/telltale --java-home /opt/java/openjdk --hub-url https://telltale.example.com --token-file /home/example/.config/telltale/java-token --service orders
telltale agents list --server https://telltale.example.com
```

SSH uses native SSH configuration, batch authentication, and optionally `--ssh-config`. Kubernetes uses native kubeconfig, or `--kubeconfig` and `--context`, and requires explicit namespace, pod, and container.

`telltale agents install java` is the same command as `telltale jvm deploy`. Instead of a hub, a Kubernetes JVM can verify short-lived tokens itself: name a target (`telltale agents install java --namespace shop sts/orders`), or add `--issuer connection://<ns>/<name>`, and the command deploys a Deployer built from the flags, signed by `connection://telltale/issuer` unless you name another, reached later as `--agent deployer/<name>/<namespace>/<pod>` over a port-forward. Neither a hub nor a token file is needed. See [Deployers](jvm-diagnostics-port.md#deployers). Linux destinations need `sh`, `uname`, `cat`, `readlink`, `install`, `tar`, `mv`, `rm`, `env`, and `sha256sum`. macOS destinations need `ps` and `shasum` in place of `cat`, `readlink`, and `sha256sum`. The installer copies and attaches the agent; profiling then uses the agent protocol.

Start remote captures in the connected hub's browser, selecting the agent seam and an agent ID or resource selector such as `service.name=orders`. Remote agent identities are namespaced and cannot be confused with a controller's local PID. A JVM disconnect releases its recordings; the dial-out connection retries with bounded backoff. Recording blobs are limited to 64 MiB.

## List agents

`telltale agents list` prints tables of locally discovered and connected agents plus saved, successfully deployed targets, grouped by namespace, cloud, or host. The tables show runtime, connection state, deployment state, and endpoint. Use `--format json` for structured output. Connected entries have `connected: true` and their live handshake details. Targets awaiting a connection have `connected: false` and a `known` record with their runtime language, names, last deployment state, and endpoint. Listing these records uses saved metadata; it does not open port-forwards or contact every target. `telltale agents get <id>` also shows these saved details. Use a JVM command such as `telltale jvm status --agent orders` to connect and inspect a target. With `--server`, listing reads the selected server's inventory from `GET /api/agents`. The browser's Agents page uses this same inventory and grouping, including saved targets and their JVM diagnostics link.

The generated `/api/openapi.json` also exposes `agents install java`. Calls to it execute on the server, and therefore use its filesystem, SSH configuration, and kubeconfig.

## Check the agent

```sh
telltale jvm status --agent orders
```

It prints whether changes are allowed, whether instrumentation is attached, and how many classes are patched. `--agent` also accepts the process ID and other [names of an agent](/concepts/agents#name-an-agent).

## Remove the agent

No command takes the agent out of a running JVM. It stays until the process ends, and a new process starts without it. While no capture runs and no class is patched, the application's own code is unchanged. Afterwards, delete the folder that you gave as `--directory`: it holds the agent and a private token for each process.

## Next steps

- [JVM diagnostics](/jvm-diagnostics-port): threads, classes, logging, tracing, and patches.
- [JVM Top](/jvm-top): follow CPU, memory, and the busiest threads.
- [JVM support snapshots](/jvm-snapshot): collect evidence in one file.
- [Agents](/concepts/agents): how Telltale finds agents, and the tokens that they use.
