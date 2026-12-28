---
description: Telltale records what programs do, inspects running ones, and gives people and jobs access that ends by itself.
---

# Telltale

Telltale is a command-line tool and a server with a web workspace. It does three jobs, and you can use each without the others:

- **Record and inspect.** See the requests, SQL, processes, logs, and profiles of a command, a running process, or a host. Recordings stay on the machine that makes them.
- **Give access.** Let people, AI agents, and continuous integration (CI) jobs use clouds, clusters, and APIs for a limited time, without handing over a credential.
- **Share secrets.** Split a secret between people and organizations, so that nobody can use it alone.

New here? [Install Telltale](/install), then follow the [quick start](/getting-started). To see how the parts connect, read [How Telltale fits together](/concepts/architecture).

## Learn by doing

| Tutorial | You end up with |
| --- | --- |
| [Trace a Go application](/tutorials/trace-go) | A small server whose requests you follow in the terminal and the browser |
| [Find a slow method in a JVM](/tutorials/diagnose-jvm) | The method that makes a running Java program slow, found without a restart |
| [Give access with your first broker](/tutorials/first-broker) | A broker that grants a role for a limited time |
| [Share your first secret](/tutorials/first-vault) | A secret that opens only when you approve |

## Find the right page

### Record a command or a process

| I want to… | Read |
| --- | --- |
| See the HTTP requests that a command makes | [Record HTTP](/proxies/http) |
| See the SQL that a command runs on PostgreSQL | [Record PostgreSQL](/proxies/postgres) |
| See its calls to AI services, Kubernetes, or AWS | [AI calls](/proxies/ai), [Kubernetes calls](/proxies/kubernetes), [AWS calls](/proxies/aws) |
| Let a command call an API without having its credential | [Give access without credentials](/proxies/credentials) |
| Find out why a proxy recorded nothing | [How proxies work](/concepts/proxies#how-the-command-finds-the-proxy) |
| See requests, logs, and spans from inside a Go program | [Instrument a Go application](/go-sdk) |
| Record queries and deadlocks on SQL Server | [SQL Server captures](/sqlserver) |
| Follow what is active right now | [Top views of captures](/top) |
| Record the same things every time | [Trace definitions](/concepts/definitions) |
| Read an earlier recording again | [Replay recorded traces](/replay) |
| Know everything that can be recorded | [Trace kinds](/traces/) |

### Inspect a Java application

| I want to… | Read |
| --- | --- |
| Attach to a running Java virtual machine (JVM) | [Install the Java agent](/java-agent) |
| Watch its CPU, memory, and busiest threads | [JVM Top](/jvm-top) |
| Trace a method, read a class, or patch one | [JVM diagnostics](/jvm-diagnostics-port) |
| Collect evidence for a support case | [JVM support snapshots](/jvm-snapshot) |

### Give people and jobs access

| I want to… | Read |
| --- | --- |
| Understand roles, grants, and approval | [Access Proxy concepts](/access-proxy/concepts) |
| Use a role that somebody set up for me | [Set up your computer](/access-proxy/setup) |
| Run a broker for my organization | [Run a broker](/access-proxy/broker) |
| Open APIs whose secret nobody should hold | [Run the access gateway](/access-proxy/gateway) |
| Check a policy before I merge it | [Review a policy](/access-policies) |
| Let GitHub Actions deploy to Cloudflare | [Cloudflare gateway](/cloudflare-gateway) |
| Let agents use tools on MCP servers | [MCP gateway](/mcp-gateway) |

### Share secrets

| I want to… | Read |
| --- | --- |
| Understand who can open what | [Vault concepts](/vault/concepts) |
| Share a secret with another organization | [Share secrets between organizations](/vault) |
| Approve a request on my own device | [Approve on a Mac or iPhone](/vault/apps) |

### Run a server

| I want to… | Read |
| --- | --- |
| Keep Telltale running for a team | [Run Telltale as a service](/server/) |
| Run it in a cluster | [Run on Kubernetes](/server/kubernetes) |
| Decide who can reach it | [Secure a server](/server/security) |
| Know what it stores, and for how long | [Storage and retention](/server/storage) |
| Collect traces from OpenTelemetry | [OpenTelemetry receiver](/otlp-receiver) |
| Act when a group of processes uses too much | [Resource monitoring rules](/rules) |
| Use the browser instead of the terminal | [Web workspace](/web-ui) |

## Look something up

- [Command line](/reference/cli): every command and flag. `telltale <command> --help` has the same.
- [Configuration and environment](/reference/configuration): files, folders, and environment variables.
- [HTTP API](/reference/http-api): the routes of a server.
- [Glossary](/concepts/glossary): the terms and acronyms of these pages.
- [Troubleshooting](/troubleshooting): what to do when something doesn't work.
