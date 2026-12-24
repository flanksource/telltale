# Install the Java agent

Attach Telltale's agent to a running JVM to record it, inspect it or change it. This page covers one JVM on this machine, over SSH or in Kubernetes. To manage the agents of a whole workload, use a [Deployer](jvm-diagnostics-port.md#deployers). [Profiling a local JVM](traces/jvm_jfr.mdx#local-jvm) works without the agent.

## Local JVM

The Java agent supports Java 8 with JFR and Java 11+. It bundles async-profiler libraries for Linux x64/arm64 and macOS. Native profiling needs the platform permissions required by the selected event. The installer uses a JDK with Attach API; for Java 8, set `--java-home` to the target-compatible JDK so its `tools.jar` is included. Dynamic attachment must be enabled and the installer must have permission to attach to the target JVM.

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

`telltale agents install java` is the same command as `telltale jvm deploy`. Instead of a hub, a Kubernetes JVM can verify short-lived tokens itself: name a target (`telltale agents install java --namespace shop sts/orders`), or add `--issuer connection://<ns>/<name>`, and the command deploys a Deployer built from the flags, signed by `connection://telltale/issuer` unless you name another, reached later as `--agent deployer/<name>/<namespace>/<pod>` over a port-forward. Neither a hub nor a token file is needed. See [Deployers](jvm-diagnostics-port.md#deployers). Destinations require POSIX `ps`, `install`, `dd`, `mv`, `rm`, `uname`, and `sha256sum` (or `shasum` on macOS). The installer copies and attaches the agent; profiling then uses the agent protocol.

Start remote captures in the connected hub's browser, selecting the agent seam and an agent ID or resource selector such as `service.name=orders`. Remote agent identities are namespaced and cannot be confused with a controller's local PID. A JVM disconnect releases its recordings; the dial-out connection retries with bounded backoff. Recording blobs are limited to 64 MiB.

## List agents

`telltale agents list` prints tables of locally discovered and connected agents plus saved, successfully deployed targets, grouped by namespace, cloud, or host. The tables show runtime, connection state, deployment state, and endpoint. Use `--format json` for structured output. Connected entries have `connected: true` and their live handshake details. Targets awaiting a connection have `connected: false` and a `known` record with their runtime language, names, last deployment state, and endpoint. Listing these records uses saved metadata; it does not open port-forwards or contact every target. `telltale agents get <id>` also shows these saved details. Use a JVM command such as `telltale jvm status --agent orders` to connect and inspect a target. With `--server`, listing reads the selected server's inventory from `GET /api/agents`. The browser's Agents page uses this same inventory and grouping, including saved targets and their JVM diagnostics link.

The generated `/api/openapi.json` also exposes `agents install java`. Calls to it execute on the server, and therefore use its filesystem, SSH configuration, and kubeconfig.

## Verify the installer

`make test` builds the shaded agent and runs its Java and Go tests. The hub fixture normally starts its own local JVM. `TELLTALE_JVM_FIXTURE_DESTINATION` can select a disposable SSH destination, or a Kubernetes pod running `pkg/agentinstall/testdata/Workload.java` as PID 1. Set `TELLTALE_JVM_FIXTURE_HUB_HOST` to a controller address that JVM can reach, and use an absolute `KUBECONFIG` for an isolated cluster. Never point these variables at application workloads.

```sh
go test ./pkg/agentinstall
```
