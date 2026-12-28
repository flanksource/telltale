---
description: Every configuration file and environment variable that Telltale reads, with who reads it, its default, and its effect.
---

# Configuration and environment

This page lists every file and environment variable that the `telltale` command, its server, and its agents read. For flags, see the [command reference](/reference/cli). A flag takes precedence over a file or variable for the same thing.

## Folders

| Folder | Path |
| --- | --- |
| Working | `./.telltale`, and `./.connections`, in the folder where you run `telltale` |
| Global configuration | `$XDG_CONFIG_HOME/telltale`, or `~/.config/telltale`, also on macOS |
| Shared configuration | `$XDG_CONFIG_HOME/flanksource/connections`, or `~/.config/flanksource/connections`, for all Flanksource tools |
| Data | `--data-dir`, or `$XDG_CACHE_HOME/telltale`, or `~/Library/Caches/telltale` on macOS and `~/.cache/telltale` on Linux. See [Storage and retention](/server/storage) |
| Agents on this machine | `~/Library/Application Support/telltale/agents` on macOS, whatever `XDG_CONFIG_HOME` says. On Linux, `agents` in the global configuration folder |

`telltale serve` prints the folders that it uses when it starts.

A server started by launchd or systemd runs in the folder that its file names, so it may not see the `.telltale` of your project.

## Files

"Working, then global" means that the first folder that has the file wins, and the other one isn't read.

| File | Contents | Looked for in |
| --- | --- | --- |
| `config.yaml` | [General settings](#configyaml) | Working, then global |
| `traces/<name>.yaml` | [Trace definitions](/concepts/definitions) | Working, then global, then the built-in ones. By name |
| `policies/<name>.yaml` | [Egress policies](/proxies/credentials#policies). `telltale policies list` shows those in effect | Working, then global. By name |
| `groups.yaml` | [How processes are sorted into groups](/top), over the built-in rules | Working, then global |
| `profiles/` | Query profiles that the [`query`](/traces/query) kind can name | Working, then global. By name |
| `agent-tokens/<id>.json` | Hashes of [server tokens](/server/security#tokens) | Working, then global. `telltale agents token create` writes to the global one |
| `connections/*.yaml` | [Connections](/concepts/connections). Also `.yml` and `.json` | Shared, then global, then `./.connections`. **The last one wins** |
| `deployers/` | [Deployers](/jvm-diagnostics-port#deployers) that you applied, with the state of their targets. Telltale writes this | Global |
| `access-session.json` | Your [sign-in to an access broker](/access-proxy/setup). On macOS it is in the keychain, as `telltale-access` | Global |
| `vault-identity.yaml` | Who you are in a [vault](/vault/reference), and where your keys are. Name another with `--identity` | `~/.config/telltale`, whatever `XDG_CONFIG_HOME` says |

`telltale serve --rules` reads [resource rules](/rules) only from the file that you name.

### config.yaml

It has one field. Any other one is an error.

| Field | Default | Effect |
| --- | --- | --- |
| `sessionStore` | None, which keeps session state in memory | The Redis or Valkey [connection for session state](/server/storage#share-session-state), such as `connection://session-cache`. `--session-store` takes its place |

## Variables for the command and the server

| Variable | Read by | Default | Effect |
| --- | --- | --- | --- |
| `TELLTALE_API_TOKEN` | `telltale agents list` and `agents get` with `--server`, `telltale jvm top` and `jvm snapshot` with `--server`, and `telltale agents install java` with `--hub-url` | None | The [API token](/server/security#tokens) that they send to the server. The server itself doesn't read it |
| `TELLTALE_ACCESS_BROKER` | `telltale access login`, without `--broker` | The last broker that you used | Address of the access broker |
| `TELLTALE_AGENT` | `telltale serve` | On | The server runs an agent inside itself, so that you can inspect it with Telltale. `0` turns that off. The [variables of an agent](#variables-for-an-application-with-an-agent) apply to it too |
| `XDG_CONFIG_HOME` | Everything but the exceptions under [Folders](#folders) and [Files](#files) | `~/.config` | Parent of the configuration folders |
| `XDG_CACHE_HOME` | Everything | See [Folders](#folders) | Parent of the default data directory. It must be an absolute path |
| `KUBECONFIG` | Commands, connections, and captures that use a cluster | `~/.kube/config` | Kubeconfig files |
| `OP_SERVICE_ACCOUNT_TOKEN` | Connections with `onePassword` references | The sign-in of the `op` command | Service account that reads the secrets |
| `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` | Telltale's own connections, and those of its [recording proxy](/proxies/http) to the servers | None | Proxy to go out through |
| `GAVEL_DB_DSN`, `DATABASE_URL` | [`pg_proxy`](/proxies/postgres#choose-the-database), and `sql` through a proxy, if neither `--dsn` nor `--env` says which database | None | Address of the PostgreSQL server to forward to. The first one that is set wins |
| `GOPS_CONFIG_DIR` | [`gops`](/traces/goprof) and stack captures | `gops` in your system's configuration folder | Where Go processes register their gops agent |
| `HOMEBREW_PREFIX` | [`telltale top`](/top) | The usual Homebrew folders | Recognizes tools that Homebrew installed |
| `NO_COLOR` | Every command | None | Any value turns colors off, as `--no-color` does. `TERM=dumb` does too |

Connections and access roles for cloud services also use the variables of those services, such as `AWS_PROFILE`, `AWS_REGION`, and `GOOGLE_APPLICATION_CREDENTIALS`, as their own tools do.

Captures give variables to the commands that they start, such as `HTTP_PROXY` and `SSL_CERT_FILE`. [How proxies work](/concepts/proxies#how-the-command-finds-the-proxy) lists those.

## Variables for an application with an agent

The [Go SDK](/go-sdk) reads these in your application, when the agent starts. What your code sets in `telltale.Options` takes precedence for the address and token. For the two that turn something on, either is enough.

| Variable | Default | Effect |
| --- | --- | --- |
| `TELLTALE_AGENT` | Off | With the package `sdk/auto`, `1` starts the agent. An application that calls `telltale.Start` itself doesn't need it |
| `TELLTALE_URL` | None | Address of a Telltale server to connect to, such as `https://telltale.example.com`. With `sdk/auto`, it also starts the agent |
| `TELLTALE_TOKEN` | None | Token with the scope `agent` for that server. Required with `TELLTALE_URL` |
| `TELLTALE_ALLOW_MUTATION` | Off | `1` lets callers [change the application](/server/security#consent-to-changes). Only `1` counts, not `true` |
| `TELLTALE_DETECT_CLOUD` | Off | `1` asks the cloud's metadata service for the region, account, and similar attributes, for at most a quarter of a second for each request |

The agent describes itself with these too, if they are set:

| Variable | Attribute |
| --- | --- |
| `OTEL_SERVICE_NAME` | `service.name`, unless your code names the service |
| `POD_NAME`, `POD_UID`, `POD_NAMESPACE`, `NODE_NAME`, `CONTAINER_NAME` | `k8s.pod.name`, `k8s.pod.uid`, `k8s.namespace.name`, `k8s.node.name`, `k8s.container.name` |
| `AWS_REGION`, `AWS_ACCOUNT_ID` | `cloud.region`, `cloud.account.id`. The first one also sets `cloud.provider` to `aws` |
| `ECS_CONTAINER_METADATA_URI_V4`, `K_SERVICE`, `GOOGLE_CLOUD_PROJECT`, `WEBSITE_SITE_NAME` | `cloud.provider`, `cloud.platform`, and `cloud.account.id` on Amazon ECS, Google Cloud Run, and Azure App Service |

The Java agent reads no `TELLTALE_` variables. Its installer takes [flags](/java-agent) instead. To compile replacement source, it looks for a JDK in `JAVA_HOME` if the running one has no compiler.

## The access broker and gateways

`telltale access serve` reads its settings from the environment, with the same names as the broker on Cloudflare. They are in [Run a broker on Kubernetes](/access-proxy/broker-kubernetes) and [Run a broker on Cloudflare](/access-proxy/broker-cloudflare). For the Workers, see the settings of the [Cloudflare gateway](/cloudflare-gateway#settings), the [MCP gateway](/mcp-gateway#settings), and the [access gateway](/access-proxy/gateway#settings).

## For developing Telltale

You need these only to work on Telltale itself.

| Variable | Read by | Default | Effect |
| --- | --- | --- | --- |
| `TELLTALE_CLICKY_UI_DIR` | `task dev`, `task install:symlinked`, and Vite | `../clicky-ui` beside the checkout | Source of the shared user interface components |
| `TELLTALE_DEV` | Vite | Set to `1` by `telltale serve --dev` | Uses that source, with live reload |
| `TELLTALE_API_URL` | Vite | `http://localhost:8080`. `telltale serve --dev` sets it to its own address | Where the development server sends `/api` and `/health` |
| `VERSION` | `make` and `task` | `dev` | Version that is built into the program |

The tests read others that start with `TELLTALE_`, such as `TELLTALE_PROMETHEUS_LIVE`, to turn on specs that need more than the checkout.
