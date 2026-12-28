---
description: Fix common problems with recording, agents, permissions, certificates, servers, and sign-in, by the message that you see.
---

# Troubleshooting

Find your message or symptom below. The quoted texts are what Telltale prints. Add `-v` to a command for more in its log, and `telltale --version` shows which version you have.

## A run has no records

The command ran, but the summary says `0 records`. Nothing failed: the command didn't use what Telltale watches.

| Capture | Usual cause | What to do |
| --- | --- | --- |
| `http_proxy`, or `http` with a command | The program ignores the proxy variables, or it connects to `localhost`, for which many clients never use a proxy | [Check what the command gets](/concepts/proxies#how-the-command-finds-the-proxy). For Java and Node.js, see [Trust the certificate](/proxies/http#trust-the-certificate) |
| `http_proxy` | `--hosts` or `--paths` doesn't match | Run it once without them |
| `pg_proxy` | The program reads its database address from another variable, or from a file | [Name the variable with `--env`](/proxies/postgres#choose-the-database) |
| A kind that uses an agent | The application did nothing of that kind while the capture ran, or its library isn't instrumented | Make a request while it runs. See what the [Go SDK](/go-sdk) or [Java agent](/java-agent) covers |
| Any | You look at another data directory | Use the same `--data-dir` for reading and recording |

### Only the server's name is recorded

The summary says `tunnelled 1`. The proxy runs in its default mode, `connect`, which doesn't open encrypted connections. Add `--mode mitm`. See [Choose a mode](/proxies/http#choose-a-mode).

### The run is gone

`the trace store of run … is gone: pruned, or never recorded` means that 20 newer runs replaced it, or that it is in another data directory. See [The 20 newest runs](/server/storage#the-20-newest-runs).

## The command fails with a certificate error

For example, `curl` exits with code 60, `x509: certificate signed by unknown authority`, or `self-signed certificate in certificate chain`. With `--mode mitm`, Telltale opens encrypted connections with its own certificate authority, and the program doesn't trust it.

- Telltale sets the usual variables, such as `SSL_CERT_FILE` and `NODE_EXTRA_CA_CERTS`. A program that sets its own, or a Go program on macOS, doesn't use them. [Trust the certificate](/proxies/http#trust-the-certificate) says what works for each.
- To leave one server encrypted, don't include it in `--hosts`.
- If the program gets a `502` that starts with `http proxy:`, the problem is on the other side: Telltale doesn't trust the server. Pass its authority with `--upstream-ca`.

## No agent is found

| Message | Cause | What to do |
| --- | --- | --- |
| `no java agent is connected or deployed` | No Java application has the agent | [Attach it](/java-agent), or [deploy it](/jvm-diagnostics-port#deployers) |
| `no matching agent for pid …` | That process has no agent, or it belongs to another user | `telltale agents list` shows those you can reach. A Go application needs the [SDK](/go-sdk) and `TELLTALE_AGENT=1` |
| `no matching agent for selector …` | None has these attributes now | Compare them with `telltale agents get <id>`, or add `--wait` for one that starts later |
| `no agent advertises probe … for pid …` | The agent has no probe of that kind | Register it in the application. `telltale agents get <id>` lists the probes |
| `2 java agents are connected: …; name one with --agent` | Telltale can't choose | Add `--agent` with one of the names |
| `unresponsive agents: …` | An agent is there but doesn't answer | The process may be stopped or overloaded. Try again, or restart it |

**An agent is missing from the list:**

- **It connects to a server.** Then only that server sees it: `telltale agents list --server https://telltale.example.com`.
- **It logged `Telltale local listener disabled: Unix socket path too long`.** The path of your configuration folder is too long for a socket. The agent works through a server only.
- **It runs in a container.** Local discovery doesn't cross into it. Connect it to a [server](/concepts/agents#through-a-hub).

**An agent doesn't connect to a server:** its log says `agent dial token is required` without `TELLTALE_TOKEN`, and `invalid agent hub URL` if `TELLTALE_URL` has no scheme or has a query. A 401 means that the server doesn't know the token: make it as the user that runs the server.

## Telltale can't attach to a process

You can only inspect processes of your own user, unless you have more rights.

### Java

| Message | What to do |
| --- | --- |
| `attach Java agent (requires compatible JDK Attach API and permission to attach)` | Run the command as the same user as the application. Check that the application wasn't started with `-XX:+DisableAttachMechanism`. The rest of the message has the reason of the JVM |
| `JVM pid … runs …, not a JDK's bin/java: pass --java-home`, or `--java-home … lacks the Java … Attach API` | Give a full Java Development Kit of the same major version with `--java-home` |
| `agent attached but readiness was not verified` | It was loaded, but didn't answer in time. Look at the application's own log |
| `an incompatible agent is already installed; use --upgrade to replace its runtime` | Another version, or other settings, are there. Add `--upgrade`, or [restart the application](/jvm-diagnostics-port#upgrade-an-attached-runtime) |

### macOS

`telltale profile` and stack captures use Apple's `sample`. For the process of another user, it says `cannot examine process … because you do not have appropriate privileges`. Run `sudo telltale profile <pid>`. System Integrity Protection guards Apple's own programs, also from root.

macOS can't count system calls for you: `telltale profile --syscalls` prints the `dtrace` command to run as root.

### Linux

| Message | What to do |
| --- | --- |
| `kernel.perf_event_paranoid is …` | The kernel doesn't let your user use `perf`. Lower it with `sudo sysctl kernel.perf_event_paranoid=1`, run as root, or give `telltale` the capability `CAP_PERFMON` |
| `perf is not on PATH` | Install the `linux-tools` package of your kernel |
| `tracing a process that is not a child needs CAP_SYS_PTRACE or kernel.yama.ptrace_scope=0` | Run as root, or lower it with `sudo sysctl kernel.yama.ptrace_scope=0` for as long as you need it. In a container, its seccomp profile must also allow `ptrace` |

Some lines in the output of `telltale profile` only say why a better source wasn't used. If it shows a result at the end, nothing is wrong.

## A change is refused

| Message | Who refused | What to do |
| --- | --- | --- |
| `agent mutation disabled` | The application's agent | Start the application with `TELLTALE_ALLOW_MUTATION=1`, or [install the Java agent again](/server/security#consent-to-changes) with `--allow-mutation --upgrade`. For the variable, only `1` counts, not `true` |
| `caller mutation disabled` | Your own request | Add `--allow-mutation` to the command |
| `mutation disabled for …` | A Java agent, for either reason | Check it with `telltale jvm status`, and add `--allow-mutation` |

See [Consent to changes](/server/security#consent-to-changes) before you turn this on.

## The server doesn't start

| Message | What to do |
| --- | --- |
| `listen tcp 127.0.0.1:8080: bind: address already in use` | Another program has the port. Find it with `lsof -nP -iTCP:8080 -sTCP:LISTEN`, or use another with `--port`. `--port 0` finds a free one |
| `listen OTLP gRPC: … address already in use` | The same for port 4317, which an OpenTelemetry Collector may have. Use `--otlp-grpc-listen localhost:4319` |
| `otel/receiver.lock: record store is held by another process: pid …` | Another server receives traces into this data directory. Stop it, use another `--data-dir`, or leave out `--otlp` |
| `web assets unavailable; run make build or serve --dev` | The program was built without the web workspace. [Install a release](/install#install-a-release) |
| `session store: read Linux machine ID: …` or `session store: a stable machine ID is required` | `/etc/machine-id` is missing or empty, as in many container images. [Mount one](/server/storage#share-session-state) |
| `session store: …`, with another reason | The Redis or Valkey [connection](/server/storage#share-session-state) can't be found or reached. `--session-store=` starts without it |
| `invalid config.yaml: expected a sessionStore connection reference` | The file has another field, or isn't YAML. See [config.yaml](/reference/configuration#configyaml) |
| `start telltale's own agent: agent directory: … permission denied` | The configuration folder isn't writable. Correct it, or set `TELLTALE_AGENT=0` |
| `--enforce-rules requires --rules` | Name the file with the rules |
| `another rules enforcer holds the user lock` | Only one server of each user can enforce rules. Start this one without `--enforce-rules` |

## The server refuses a request

| You see | Cause | What to do |
| --- | --- | --- |
| 401 `unauthorized` | The server listens on an address other than `localhost`, and the token is missing, wrong, or deleted | Set `TELLTALE_API_TOKEN`, or send `Authorization: Bearer`. [Make a token](/server/security#tokens) as the user that runs the server |
| 403 `forbidden`, or `API token scope required` | The token is for agents | Make one with `--scope api` |
| The web workspace opens, but shows errors with 401 | The page can't send a token | [Put a proxy in front that adds it](/server/security#encryption-and-people-who-use-a-browser), or use a tunnel to a server on `localhost` |
| 403 `this server answers only to localhost` | You reach a server on `localhost` by another name, such as `host.docker.internal` or through a proxy | Start it with `--allowed-host` and [that name](/server/security#names-that-a-local-server-answers-to) |
| 403 `start or stop a run from the server's own origin` | A proxy changes the `Host` header | Keep it as it is |
| Nothing answers from outside a container | The server listens on `localhost` inside | Add `--host 0.0.0.0` |
| Live views stop after a while | A proxy buffers or cuts long responses | Turn buffering off, and allow long reads |
| 503 `resource rules are not enabled` | The server runs without rules | Start it with `--rules` |

`telltale rules status` and `telltale rules events` can't send a token, so they work only with a server on `localhost`. Use `curl` with [`/api/rules`](/reference/http-api#endpoints) for others.

## Access sign-in fails

| Message | What to do |
| --- | --- |
| `this device is not signed in` | `telltale access login` |
| `name your broker with --broker or TELLTALE_ACCESS_BROKER` | Give its address the first time |
| `nobody signed in for ten minutes` | Run it again, and finish in the browser on the same computer |
| `the broker ended this sign-in` | It lasted 12 hours, or an administrator ended it. Sign in again |
| `read the sign-in from the keychain (is it locked?)` | Unlock the keychain of your Mac, and allow `telltale` |
| `the item telltale-access in the keychain is damaged` | `security delete-generic-password -s telltale-access`, then sign in again |

[Set up your computer](/access-proxy/setup#when-something-fails) has the messages about roles and grants. For a broker that you run, see [Check its health](/access-proxy/broker#check-its-health).

## Report a problem

Open an issue on [GitHub](https://github.com/flanksource/telltale/issues) with the version, your system, the command, and its output with `-v`. **Read the output first:** it can hold addresses and data of your systems. Don't attach a recording that you wouldn't publish.
