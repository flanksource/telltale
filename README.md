# Telltale

Telltale shows what programs do, and controls what they can reach. It is one command-line tool, with a server and a web workspace inside.

- **Record a program.** See its HTTP requests, SQL statements, calls to AI services, processes, and logs. Most need no change to its code.
- **Look inside a running one.** Profile a process, trace the methods of a Java application, or see which tools use your machine's CPU and memory.
- **Give access without handing over credentials.** People, AI agents, and CI jobs ask for a role for a limited time. A command gets a short-lived credential, or a gateway keeps the secret and adds it to each request.
- **Share secrets that nobody can open alone.** A vault splits a secret between several people and clouds. It is experimental: don't put real secrets in it yet.

## Install

Each [release](https://github.com/flanksource/telltale/releases/latest) has `telltale` for macOS and Linux. For a Mac with Apple silicon:

```sh
curl -fsSL https://github.com/flanksource/telltale/releases/latest/download/telltale_darwin_arm64.tar.gz | tar -xz telltale
sudo mv telltale /usr/local/bin/
```

For other systems, checksums, the container image, and `go install`, see [Install](docs/install.md).

## Try it

Record what a command sends, with its encrypted requests decrypted:

```sh
telltale trace run --http-proxy-mode mitm -- curl -sS -o /dev/null https://example.com
```

```text
http_proxy #1 GET https://example.com:443/ 200 OK 76ms 577B
```

Then open the web workspace, and select the run:

```sh
telltale serve
```

It is at `http://localhost:8080`. The [quick start](docs/getting-started.md) continues from here.

## Find your way

| You want to | Read |
| --- | --- |
| Learn how the parts fit together | [Architecture](docs/concepts/architecture.md), [runs and records](docs/concepts/runs.md), [glossary](docs/concepts/glossary.md) |
| Record HTTP, SQL, or calls to AI services, Kubernetes, and AWS | [How proxies work](docs/concepts/proxies.md), [HTTP](docs/proxies/http.md), [PostgreSQL](docs/proxies/postgres.md), [AI](docs/proxies/ai.md), [Kubernetes](docs/proxies/kubernetes.md), [AWS](docs/proxies/aws.md) |
| Record anything else | [Every kind of capture](docs/traces/index.md) |
| Save a set of captures under a name | [Trace definitions](docs/concepts/definitions.md), with [examples](examples/definitions/README.md) |
| See what uses your machine, or why a process is hot | [Top views](docs/top.md) |
| Stop or slow down processes that use too much | [Resource monitoring rules](docs/rules.md) |
| Inspect or change a running Java application | [Install the Java agent](docs/java-agent.md), [JVM diagnostics](docs/jvm-diagnostics-port.md) |
| Add Telltale to a Go application, or run it from one | [Instrument a Go application](docs/go-sdk.md) |
| Collect OpenTelemetry traces | [OpenTelemetry receiver](docs/otlp-receiver.md) |
| Give an agent an API without its credential | [Give access without credentials](docs/proxies/credentials.md) |
| Give people, agents, and CI jobs access for a limited time | [Access Proxy](docs/access-proxy/index.md), [write a policy](docs/access-policies.md), [examples](examples/access-proxy) |
| Deploy to Cloudflare from GitHub Actions without a stored token | [Cloudflare gateway](docs/cloudflare-gateway.md) |
| Give agents an MCP server without its credential | [MCP gateway](docs/mcp-gateway.md) |
| Share secrets between organizations | [Vault](docs/vault.md) |
| Run Telltale for a team | [Run it as a service](docs/server/index.md), [secure it](docs/server/security.md), [storage](docs/server/storage.md) |
| Look up a command, setting, or route | [Command line](docs/reference/cli.mdx), [configuration](docs/reference/configuration.md), [HTTP API](docs/reference/http-api.md) |
| Fix a problem | [Troubleshooting](docs/troubleshooting.md) |

## Develop

### Build from source

Install Go 1.27.5, a Java Development Kit (17 or 21 recommended), Node.js 24, pnpm 11.22.0, [Task](https://taskfile.dev/installation/), Gavel, and actionlint. The `packageManager` field in `package.json` sets the version of pnpm.

```sh
make setup
make build
.bin/telltale serve
```

`make build` writes `.bin/telltale`, the frontend to `webapp/dist`, and the page of the vault hub to `webapp/hubpage/dist`. Git ignores all of them. `make binary` compiles with the frontend that is there, without Node.js or pnpm. `--version` reports `dev`, unless you set it: `VERSION=v0.0.1 make build`. A plain checkout compiles, but can't serve the web workspace until `make build` has built it.

### Work on the frontend

The frontend uses React, Vite, and [Clicky UI](https://github.com/flanksource/clicky-ui). For development, it reads Clicky UI from a checkout beside this one, at `../clicky-ui`. Install that checkout's dependencies first, as it describes. Then run:

```sh
make dev
```

This runs `telltale serve --dev`. It starts Vite on a free port and sends `/api` and `/health` to Go. Open the Vite URL that it prints to see changes as you save. After a change to Go code, restart it. Ctrl+C stops both.

| You want to | Use |
| --- | --- |
| Use another checkout of Clicky UI | `TELLTALE_CLICKY_UI_DIR=/path/to/clicky-ui task dev` |
| Choose the ports | `task dev -- --port 8180 --ui-port 5174` |
| Start it outside the repository | `--web-dir` |
| Install a binary with the local Clicky UI in it | `task install:symlinked` |

A pnpm workspace override links `@flanksource/clicky-ui` to `../clicky-ui/packages/ui`. For a full build after a change there, build that package first:

```sh
pnpm --dir ../clicky-ui --filter @flanksource/clicky-ui build
make build
```

Before a release that uses the published package, remove the override and regenerate the lockfile.

Vite 8 bundles with Rolldown. React is in a shared chunk, and each page loads on its own. HTML is checked for changes on each visit, and files with a hash in their name are cached for good.

Go commands use your own `go.work`, if you have one. CI uses `go.work.ci`, which adds the SDK modules in this repository, and replacements for their unpublished `v0.0.0` versions.

### Check your changes

```sh
make lint
make test
task e2e
make clean
```

`make test` builds first, then runs Ginkgo through Gavel, and Vitest for the frontend and the live API. `task e2e` runs the proxies of the built program against real servers, from the fixtures in [`e2e/proxies`](e2e/proxies). It needs curl, `psql`, and `kubectl`, and downloads PostgreSQL and a Kubernetes API server the first time.

`make generate` writes the resource definitions in `crds/`, and the other generated tables. To work on this documentation, run `npm install` and `npm run dev` in `docs/`.

### Find the code

You can import these packages from other Go programs. To start and serve runs, use the root package: see [Instrument a Go application](docs/go-sdk.md).

| Package | Purpose |
| --- | --- |
| `pkg/tracing` and its kinds, such as `http`, `sql`, `process`, `groups`, `jfr`, and `sqlserver/*` | The framework for captures, and the captures |
| `pkg/definition` | The `TraceDefinition` resource: its fields, validation, compilation to a run, files, and HTTP routes |
| `pkg/traces` | The store of each run, and the list of kinds |
| `pkg/traceserve` | Opens a run's store, and serves its records, exports, and checkpoints |
| `pkg/proxy/{credproxy,kubeproxy,mcpproxy,proxylog}` | Proxies that add credentials, reverse proxies for Kubernetes and MCP, and the log of requests |
| `pkg/credentials` and `pkg/credentials/{agentcreds,credsync,apitoken}` | Provider keys on this machine, the logins of agent CLIs, publishing credentials, and bearer tokens |
| `pkg/proxy/{cloudflare,cedar,gateway}`, `cmd/gateway-worker`, `gateway` | The [Cloudflare gateway](gateway/README.md) |
| `pkg/proxy/{mcp,signin,transform}`, `cmd/mcp-worker`, `cmd/transform-worker`, `gateway` | The [MCP gateway](gateway/MCP.md) |
| `pkg/access` | `AccessPolicy`: validation, summaries of roles, and decisions |
| `pkg/access/broker`, `pkg/access/broker/api` | Grants, with a record of each step, on SQLite or D1, and the broker's HTTP API and Go client |
| `cmd/access-worker`, `gateway` | The [Worker](gateway/ACCESS.md) that runs the broker and signs people in |
| `internal/accessoperator` | The [operator](gateway/ACCESS.md#use-the-operator) that runs brokers from `AccessBroker` resources |
| `pkg/access/session`, `pkg/access/proof` | A person's sign-in on their device, and proof that a request comes from that device (DPoP) |
| `pkg/access/credential` | What each type of target implements. `pkg/access/kinds.go` lists the types |
| `pkg/access/{aws,kubernetes,github,gcp,ai,cloudflare,mcp,http,oidc}` | Those types |
| `pkg/access/gateway`, `cmd/access-gateway-worker` | The gateway for roles whose secret stays there |
| `pkg/access/issuer` | An OpenID Connect issuer, which clouds and clusters trust to say who holds a grant |
| `pkg/vault`, `cmd/telltale-vault`, `clients/apple` | The [vault](docs/vault.md), and its apps for Mac and iPhone |

A new kind of capture needs no change to the command line. Register it with `traces.Register` in your package's `init()`, and `telltale run <kind>`, its flags, the start form, and `/api/openapi.json` include it.

### Release

Every push to `main` makes a release. It doesn't wait for tests or lint, so merge only what passed CI. The job checks out the pushed commit, and builds it with the locked, published dependencies. It then makes one detached commit with the built `webapp/dist` and `webapp/hubpage/dist`, the Java agent's JAR, and the module versions and checksums. No generated files are committed to `main`.

```text
main:        A --- B --- C
                   \
                    release commit <- sdk/v0.0.1, v0.0.1
```

- **Versions** start at `v0.0.1`, and each release raises the patch number past every stable version of the root or SDK tags.
- **Tags** of the SDK modules and the root point to the same commit. The checksums are calculated before the commit, so the SDK tags can go first, and the root build can find them with `GOWORK=off` before its own tag exists.
- **A retry** uses the same release commit only if its parent is the pushed commit, and only assets and module files changed. Tags never move.
- **`replace` directives** stop Go from installing a command. The job removes those of the SDK, and fails on any other.

Every download is then built and started on its own system, and the release is installed with `go install`. Only after that is the GitHub release published. It has the CLI (`checksums.txt`), and the Cloudflare gateway, the MCP gateway, the access broker, and its gateway (`SHA256SUMS`).

Tests cover the release scripts with temporary Git repositories. Don't run them in your checkout.

## License

Copyright (c) 2026 Flanksource Inc. Telltale is under the [Business Source License 1.1](LICENSE): you may copy, change, and share it, and use it for anything but production. Each version becomes Apache 2.0 four years after its release. Production use before then needs a commercial license from Flanksource.

The SDKs in `sdk/` are under [Apache 2.0](sdk/LICENSE), so an application that links them can run in production.
