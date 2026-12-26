# Telltale

Telltale records traces and process activity for commands, running processes, and hosts. Explore captures from the terminal or the web workspace, receive OpenTelemetry traces, and monitor resource usage across process groups.

[Get started](/getting-started)

## Explore the guides

- **Concepts:** [runs and records](/concepts/runs), [seams](/concepts/seams), [connections](/concepts/connections), [trace definitions](/concepts/definitions) and [proxies](/concepts/proxies).
- **Proxies:** record a command's [HTTP requests](/proxies/http) or [PostgreSQL statements](/proxies/postgres), its calls to [AI services](/proxies/ai), [Kubernetes](/proxies/kubernetes) or [AWS](/proxies/aws), or [give it access without credentials](/proxies/credentials).
- [Web workspace](/web-ui): start captures, inspect records, manage connections, and explore traces.
- [OpenTelemetry receiver](/otlp-receiver): receive traces over OTLP and inspect them in Telltale.
- [Resource monitoring rules](/rules): preview CEL-based rules and configure hooks for process groups.
- [Replay recorded traces](/replay): read the captures of a finished run again.
- [Top views of captures](/top): follow what is active now, sample by sample.
- [SQL Server captures](/sqlserver): record statements and deadlocks.
- [JVM diagnostics](/jvm-diagnostics-port): inspect, trace and patch a running JVM. Start by [installing the Java agent](/java-agent), then use [JVM Top](/jvm-top) or collect a [support snapshot](/jvm-snapshot).
- [Access Proxy](/access-proxy/): give people, agents and CI jobs access for a limited time, without handing over credentials.
- [Cloudflare gateway](/cloudflare-gateway): let GitHub Actions deploy to Cloudflare without a stored token.
- [Trace kinds](/traces/): choose a capture and see its target, options, and examples.

For the full command and configuration reference, see the [repository README](https://github.com/flanksource/telltale#readme). The CLI also provides `telltale --help` and help for each subcommand.
