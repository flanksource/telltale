---
description: What a Telltale agent is, how Telltale finds and names one, and what it can do to your application.
---

# Agents

An **agent** is a part of Telltale that runs inside your application. It sees what a proxy can't: requests that come in, SQL on an encrypted connection, log records, spans, and the state of the runtime.

An agent offers **probes**, and a capture arms one. Until then the probe collects nothing, and when the capture ends it is disarmed. Each probe has the name of a [trace kind](/traces/), such as `http` or `logs`.

These agents have nothing to do with AI agents, and an agent isn't needed for the [`proxy`, `process`, `host`, and `connection` seams](/concepts/seams).

## Go and Java

| | Go | Java |
| --- | --- | --- |
| Added by | Importing the [Go SDK](/go-sdk) and building again | [Attaching the Java agent](/java-agent) to the running process |
| Restart needed | Yes | No |
| Sees | What you wrap or register: HTTP handlers and clients, `slog`, spans, SQL, and more | HTTP, SQL, messages, and spans of the libraries that it supports, and any method that you name |
| Always there | Goroutine stacks and Go profiles | Threads, memory, classes, and Java Management Extensions (JMX) |
| Can be removed by | Closing the agent in your code | Restarting the application |

A Java agent also answers the [`telltale jvm` commands](/jvm-diagnostics-port), which read or change the runtime at once, without a capture.

## How Telltale reaches an agent

### On the same machine

An agent writes a small file to the `telltale/agents` folder of your user configuration directory, named after its process ID (PID). It holds the agent's address and a random token, and only you can read it. That is how `telltale` finds the agents of your own processes.

The configuration directory is `~/Library/Application Support` on macOS. On Linux it is `$XDG_CONFIG_HOME`, or `~/.config`. A Go agent listens on a Unix socket in the same folder, and a Java agent on a port that only this machine can reach.

### Through a hub

A server that agents connect to is a **hub**. Every `telltale serve` is one. The agent opens a WebSocket connection to it, so the application needs no open port. If the connection drops, the agent tries again, waiting a little longer each time: up to about 45 seconds for Go.

Give the application the server's address and an agent token:

```sh
telltale agents token create checkout    # on the server, as the user that runs it
```

Captures on these agents run on the server. Start them from its [web workspace](/web-ui) or its [HTTP API](/reference/http-api), not with `telltale run` on your own computer, which can't see them.

### In a cluster

A [Deployer](/jvm-diagnostics-port#deployers) puts the Java agent into the pods that you choose. Telltale then connects to each agent, usually through a port-forward, with a token that lasts for a short time and is only for that pod. It needs no hub.

## Name an agent

```sh
telltale agents list                                  # on this machine, and deployed ones
telltale agents list --server https://telltale.example.com    # on a hub
```

| Agent | Its ID |
| --- | --- |
| On this machine | The PID, such as `4242` |
| On a hub | `hub/` and a random name, which changes when the application restarts |
| Deployed | `deployer/<deployer>/<namespace>/<pod>` |

Choose the agent of a capture in one of these ways:

| Option | Chooses |
| --- | --- |
| `--agent 4242` | One agent, by its ID. A short name works too: its service, its pod, its deployer, or the start of one of these. If several match, Telltale lists them |
| `--pid 4242` | The agent of that process on this machine |
| `--selector service.name=checkout` | Every agent with these attributes, separated by commas. All of them are recorded in the same capture, also those that connect while it runs. At least one must be connected at the start |
| `--selector service.name=checkout --wait` | The same, but if there is no such agent yet, the capture waits for the first one |

If only one agent can record what you ask for, you can leave all of them out for a kind whose default seam is `agent`.

An agent describes itself with attributes that have OpenTelemetry's names: `service.name`, `host.name`, `process.pid`, and, where they apply, `container.id`, `k8s.pod.name`, `k8s.namespace.name`, and `cloud.region`. `telltale agents get <id>` prints them.

:::note
A Go agent has a service name for `--agent` only if the program sets it with `Options.Service`. If it comes from `OTEL_SERVICE_NAME`, use `--selector service.name=…`.
:::

## Tokens

| Token | Lets its holder |
| --- | --- |
| Agent scope, the default | Connect an application to the hub |
| API scope: `--scope api` | Use the server's API. It can also connect an agent |

`telltale agents token create` prints a token once. The server keeps only its hash, in the `agent-tokens` folder of its [configuration](/reference/configuration). To end a token, delete its file there.

A hub always asks agents for a token, also on `localhost`. It asks for an API token only if it listens beyond `localhost`: see [Secure a server](/server/security).

## What an agent can change

An agent refuses to change the application, unless both sides agree:

1. **The agent allows it.** Install the Java agent with `--allow-mutation`. For Go, set `AllowMutation`, or start the program with `TELLTALE_ALLOW_MUTATION=1`.
2. **The caller asks for it**, with `--allow-mutation` on the command.

If one is missing, the request is refused: `agent mutation disabled` means the first, and `caller mutation disabled` means the second.

| Runtime | Needs permission |
| --- | --- |
| Go | Changing log levels during a [logs](/traces/logs) capture, and the `mutex` and `block` profiles, which make the runtime collect more |
| Java | Tracing methods with [jvm_trace](/traces/jvm_trace), changing them with [jvm_redefine](/traces/jvm_redefine), and evaluating expressions with [jvm_ognl](/traces/jvm_ognl). Also changing log levels, patching classes, running scripts, writing to JMX or calling its operations, and installing extensions |

**Recording traffic doesn't need permission.** Without either flag, a Java agent records HTTP, SQL, messages, and spans, with bodies and statements. So treat access to an agent as access to the application's data.

What a capture changes is put back when it ends. Changes that you make to a JVM with a command stay until you undo them or their time runs out.

:::warning
A Java agent that allows changes can run any code in the application. Only allow it where you would let the same people attach a debugger.
:::

## Telltale's own agent

Telltale can be inspected in the same way. `telltale serve` starts an agent for itself, so you see it in the list as `telltale`. Turn it off with `TELLTALE_AGENT=0`. Other commands start one only with `TELLTALE_AGENT=1`, or if `TELLTALE_URL` is set.

This differs from the `self` seam, which records inside the `telltale` process that runs the capture. It differs also from `telltale serve --self-trace`, which sends the server's requests to its own [OpenTelemetry receiver](/otlp-receiver#trace-telltale-itself) as spans.

## Next steps

- [Trace a Go application](/tutorials/trace-go), or [find a slow method in a JVM](/tutorials/diagnose-jvm).
- [Instrument a Go application](/go-sdk).
- [Install the Java agent](/java-agent).
