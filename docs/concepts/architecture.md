---
description: The parts of Telltale, which of them each job needs, where they run, and what talks to what.
---

# How Telltale fits together

Telltale has three areas: recording, access, and secrets. They share a command-line tool and some file formats, but no service. You can record without a broker, run a broker without a vault, and use one gateway without the others.

## Which parts you need

| Job | You need | You don't need |
| --- | --- | --- |
| Record a command on your machine | `telltale` | A server, an agent, or an account |
| Record inside a running Go program | `telltale`, and the [Go SDK](/go-sdk) in the program | A server |
| Inspect a Java virtual machine (JVM) | `telltale`, which includes the [Java agent](/java-agent) | A change to the application |
| See recordings in a browser | `telltale serve` | |
| Record programs on other machines | A server that they can reach, as a [hub](#agents) | A broker |
| Give time-limited access | A [broker](/access-proxy/broker), and `telltale` on the computer of whoever uses a role | A server, or an agent |
| Give access to APIs that need a stored secret | A broker and an [access gateway](/access-proxy/gateway) | |
| Let GitHub Actions deploy to Cloudflare | The [Cloudflare gateway](/cloudflare-gateway) | A broker |
| Let agents and people use MCP servers | The [MCP gateway](/mcp-gateway) | A broker |
| Use a secret that nobody can open alone | A [vault network](/vault/concepts) | A broker |

## Record and inspect

```text
 telltale run …                          telltale serve
 (your terminal)                         (web workspace and HTTP API)
      │                                         │
      └──────────────────┬──────────────────────┘
                         │ starts captures
      ┌──────────────┬───┴──────────┬──────────────────┐
      ▼              ▼              ▼                  ▼
 recording proxy   agent in       operating system   database, log store,
 beside a command  a process      of this host       or cluster
      │              │              │                  │
      └──────────────┴───────┬──────┴──────────────────┘
                             ▼ records
                  run in the data directory
```

- **The command line** starts captures, and prints and reads what they recorded. It doesn't need a server: `telltale run` does the recording in its own process.
- **The server**, `telltale serve`, does the same from a browser or over its HTTP API. It listens on `localhost:8080` unless you choose otherwise. It can also receive [OpenTelemetry traces](/otlp-receiver), watch [resource rules](/rules), and accept connections from agents.
- **A [run](/concepts/runs)** is one recording. Each capture in it writes records to the run's folder in the data directory. The command line and a server that use the same data directory see the same runs, which is how you record in a terminal and look in a browser.
- **A [seam](/concepts/seams)** is where a capture gets its data: one of the boxes in the middle of the drawing.

### Recording proxies

A [recording proxy](/concepts/proxies) starts with a run and stops with it. It is on your machine, between the command and the real server. The HTTP proxy can also [add credentials](/proxies/credentials) that the command never sees, following an `EgressPolicy`.

### Agents

An [agent](/concepts/agents) is Telltale's code inside your application. It does nothing until a capture asks for something. It is reached in one of three ways:

| Way | Connection | For |
| --- | --- | --- |
| Local | A socket on the same machine | Processes that you run as the same user |
| Hub | The agent connects out to a server, and stays connected | Other machines, and networks that nothing can connect into |
| Deployed | Telltale connects to the agent in a pod, usually through a port-forward | JVMs in Kubernetes, with a [Deployer](/jvm-diagnostics-port#deployers) |

## Access Proxy

```text
 person or job
      │ signs in, asks for a role
      ▼
 broker ── policies, approvals, record of grants
      │
      ├─ install ───────► a short-lived credential ──► AWS, Google Cloud,
      │                   on the person's computer     Kubernetes, GitHub
      │
      └─ remote-proxy ──► a token for the gateway
                                 │
                                 ▼
                          access gateway ────────────► Anthropic, OpenAI,
                          adds the stored secret       Cloudflare, MCP, HTTP
```

- **The broker** decides. It checks each request against your `AccessPolicy` documents, records the grant, and signs short-lived tokens. It runs on [Cloudflare](/access-proxy/broker-cloudflare) or on [Kubernetes](/access-proxy/broker-kubernetes).
- **The access gateway** is a separate Cloudflare Worker that holds the secrets which the broker must not have. It trusts only the broker's tokens, and checks each request before it adds the secret.
- **The operator**, `telltale access operator`, is optional. It runs a broker in Kubernetes for each `AccessBroker` resource.
- **The command line** is the client: `telltale access login`, `request`, and `exec`.

Clouds and clusters trust the broker's signature, so it stores no cloud keys. Not every kind of approval and delivery is available yet: see [what works today](/access-proxy/concepts#what-works-today).

The recording proxy and Access Proxy are different things. The first runs on your machine for the length of one command. The second is a service for an organization.

## Gateways for one purpose

Both are Cloudflare Workers that you deploy in your own account. Neither needs a broker, and neither shares anything with one.

| Gateway | Who calls it | What it does |
| --- | --- | --- |
| [Cloudflare gateway](/cloudflare-gateway) | GitHub Actions jobs, with the token that GitHub signs for them | Decides on each call to Cloudflare's API, and adds the real token |
| [MCP gateway](/mcp-gateway) | AI agents and people's apps | Decides which tools of a Model Context Protocol (MCP) server each may use, and adds the server's credential |

## Vault

A vault network has no central server that can approve. Each organization keeps a ledger, and each holder of a share reads all the ledgers and decides for itself.

| Part | Runs on |
| --- | --- |
| `telltale vault` | The computer of whoever asks or approves. There are also [apps for Mac and iPhone](/vault/apps) |
| Vault | A cloud machine, where approved operations are done |
| Ledger | One for each organization |
| Observer | Any machine that can check a vault from outside |

Read [vault concepts](/vault/concepts) for how they agree, and what isn't proven yet.

## What each part keeps

| Part | Keeps | Where |
| --- | --- | --- |
| Command line and server | Runs, and received spans | The [data directory](/server/storage) |
| Command line and server | Connections, definitions, and hashes of agent tokens | The [configuration folders](/reference/configuration) |
| Agent | No records. What no capture asks for isn't collected | |
| Broker | Grants, their record, and sign-ins | A D1 database, or a SQLite file on a volume |
| Access gateway | The secrets of upstreams | Worker secrets |

## Next steps

- [Follow the quick start](/getting-started) to make your first recording.
- [Choose a seam](/concepts/seams) for what you want to see.
- [Set up your computer](/access-proxy/setup) to use a role.
