# Application and build trace definitions

Each YAML file is a complete `TraceDefinition`. Pass its path to `telltale run --definition`, or copy it to `.telltale/traces/<metadata.name>.yaml` in your project to select it by name. Run build commands in the target project's directory and adjust the definition path to point to your copy.

| Runtime | Application | Build |
| --- | --- | --- |
| Java | [java-app.yaml](java-app.yaml): Flight Recorder samples, thread identities, process resources and descriptors | [java-build.yaml](java-build.yaml): Gradle/Maven process tree and resource samples |
| Go | [go-app.yaml](go-app.yaml): gops goroutine dumps, heap profiles, process resources and descriptors | [go-build.yaml](go-build.yaml): compiler, linker, and cgo process tree and resource samples |
| Node | [node-app.yaml](node-app.yaml): process tree, resources, open files, and network sockets | [node-build.yaml](node-build.yaml): bundler, type checker, and worker process tree and resource samples |

[agent-egress.yaml](agent-egress.yaml) enforces egress instead of only recording it. Each `endpoints` entry routes requests to a connection, which authenticates them, while the client holds only the placeholder the endpoint names. `auth.mode: oidc` makes every caller present a workload identity token, such as a Kubernetes service account token, in the proxy URL; `auth.oidc` lists every issuer whose tokens are accepted. `EgressPolicy` resources, in the same file or under `.telltale/policies`, say in Cedar which callers may do what through the `endpoints` they name. A caller is `Workload::"<issuer>/<subject>"`, and actions are groups such as `read` or GitHub operations such as `github:pulls/create`, on a `Repository` or an `Organization`. See [Policies](../../docs/proxies/credentials.md#policies). Anything an endpoint routes that no rule permits to that caller gets 403. Run it without a command (`telltale run --definition ./examples/definitions/agent-egress.yaml`) to serve the proxy until stopped.

An endpoint backed by a GitHub App connection sends short-lived installation tokens instead of a long-lived personal access token. Its `scope` limits each token to the repositories and permissions the endpoint needs, so GitHub refuses anything outside them as well. The proxy mints a token when it starts, which fails the start on bad App credentials or scope, and replaces it before it expires. Only GitHub App connections take a `scope`.

```yaml
spec:
  connections:
    - name: github-app
      type: github
      certificate: {valueFrom: {onePassword: op://vault/github-app/private-key}}
      properties: {authType: github-app, appID: "12345", installationID: "67890"}
  proxy:
    http:
      - name: egress
        mode: mitm
        endpoints:
          - name: github
            connection: connection://github-app
            placeholder: ghs_placeholder_homelab
            scope:
              repositories: [homelab] # names without the owner
              permissions: {contents: read, issues: read}
```

```sh
telltale definitions validate ./examples/definitions/java-app.yaml
telltale run --definition ./examples/definitions/java-app.yaml --pid 1234 --duration 1m
telltale run --definition ./examples/definitions/go-app.yaml --pid 1234 --duration 1m
telltale run --definition ./examples/definitions/node-app.yaml -- node server.js
telltale run --definition ./examples/definitions/java-build.yaml -- ./gradlew --no-daemon build
telltale run --definition ./examples/definitions/go-build.yaml -- go build ./...
telltale run --definition ./examples/definitions/node-build.yaml -- pnpm run build
```

Replace `1234` with the application's process ID. Java profiling requires `jcmd` from a compatible Java Development Kit (JDK) on `PATH`, Flight Recorder support, and permission to attach to that application; see [JVM capture prerequisites](../../docs/traces/jvm_jfr.mdx#local-jvm). The Go application must already run `github.com/google/gops/agent`, with its port file readable by Telltale. Both app definitions read checkpoints every 10 seconds; `--every` overrides this. The Node definition uses OS process observation and does not collect V8 heap or CPU profiles.

All six definitions collect process resources and descriptor facets from the host's process table and the kernel's lists of open files and sockets. They restrict captured environment variables to the listed runtime settings. Builds also sample CPU, memory, and disk IO every 250 milliseconds, and finish when the command exits. Sampling can miss processes that exit between observations. Use Gradle's `--no-daemon` so the build does not reuse a daemon outside the traced tree; likewise, detached workers from an earlier build are outside the captured descendants.

To inspect results, run `telltale trace list`, then `telltale serve` with the same data directory and open the recorded run in the web UI. See [checkout.yaml](checkout.yaml) for proxies, connected agents, metrics, and queries, or [logs-and-queries.yaml](logs-and-queries.yaml) for a host-only run.
