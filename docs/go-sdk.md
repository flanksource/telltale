---
description: Add Telltale's agent to a Go program, choose what it can record, and start recordings from Go code.
---

# Instrument a Go application

Telltale can record what happens inside a Go program: the requests that it serves and sends, its logs and spans, its SQL, and its runtime profiles. To allow that, you add the SDK, which runs a small [agent](/concepts/agents) in the program. Nothing is recorded until you start a capture.

This page has every option. For a first try, follow [Trace a Go application](/tutorials/trace-go). To record a program without changing it, use a [proxy](/concepts/proxies).

There are two Go packages for two jobs:

| You want to | Import |
| --- | --- |
| Let Telltale look inside your program | `github.com/flanksource/telltale/sdk` |
| Start recordings from your program, and serve them | `github.com/flanksource/telltale`. See [Run recordings from Go](#run-recordings-from-go) |

## Install the SDK

```sh
go get github.com/flanksource/telltale/sdk@latest
```

The SDK needs Go 1.27.4 or later. The `captain` and `commonsdb` modules need 1.27.5.

Each part is a module of its own, so that you download only what you use. A release gives all of them the same version. Its tags are `sdk/v0.0.47`, `sdk/otel/v0.0.47`, and so on, but you only write the version: `go get github.com/flanksource/telltale/sdk/otel@v0.0.47`. Keep them all at one version.

| Module | Adds |
| --- | --- |
| `…/telltale/sdk` | The agent, HTTP, `slog`, spans, profiles, and stacks |
| `…/telltale/sdk/auto` | [Starting from the environment](#start-from-the-environment) |
| `…/telltale/sdk/otel` | [Spans of the OpenTelemetry SDK](#opentelemetry-spans) |
| `…/telltale/sdk/commonsdb` | [SQL and HTTP of `commons-db`](#sql) |
| `…/telltale/sdk/commonslog` | [Logs of the `commons` logger](#logs) |
| `…/telltale/sdk/clicky` | [Commands run with `clicky`](#commands) |
| `…/telltale/sdk/captain` | [Calls to AI models with `captain`](#calls-to-ai-models) |

## Start the agent

Choose one of the two ways. Don't use both: a program can have only one agent that listens on this machine.

### Start from the environment

Import `sdk/auto` for its side effects:

```go
import _ "github.com/flanksource/telltale/sdk/auto"
```

The program behaves as before unless you set one of these when it starts:

| Variable | Effect |
| --- | --- |
| `TELLTALE_AGENT=1` | Starts the agent, for `telltale` on the same machine |
| `TELLTALE_URL` | Starts the agent, and also connects it to the server at this address |
| `TELLTALE_TOKEN` | The agent token for that server. It is required with `TELLTALE_URL` |

It also makes `http.DefaultClient` record its requests. Other clients, and `http.DefaultTransport`, stay as they are: [wrap them yourself](#http). If the agent can't start, the program logs the reason and goes on.

### Start in code

Start the agent yourself to name the service, or to choose its options:

```go
import telltale "github.com/flanksource/telltale/sdk"

agent, err := telltale.Start(telltale.Options{Service: "shop", Version: "1.4.2"})
if err != nil {
    return err
}
defer agent.Close()
```

`Start` always starts the agent, whatever `TELLTALE_AGENT` says. Put it behind a setting of your own if you want to turn it off. It returns an error, for example for a server address without a token, and you decide whether the program goes on. `Close` ends all captures and connections.

| Option | Meaning |
| --- | --- |
| `Service` | The name to use with `--agent`, and the attribute `service.name` |
| `Version` | Your program's version |
| `Labels` | More attributes, to use with `--selector` |
| `Dial`, `Token` | The server to connect to, and its token. By default `TELLTALE_URL` and `TELLTALE_TOKEN` |
| `Listen` | Empty for a Unix socket, or `tcp` for a free port that only this machine can reach |
| `ConfigDir` | Where to keep the file that lets `telltale` find the agent. If you change it, `telltale` doesn't find it |
| `Probes` | The only probes to offer, such as `[]string{"http", "logs"}`. Empty offers all of them |
| `AllowMutation` | Lets captures [change log levels and profiling rates](/concepts/agents#what-an-agent-can-change) |
| `DetectCloud` | Asks the cloud's metadata service for the account and region, for up to a quarter of a second |
| `BlockProfileRate` | The rate that your program uses for block profiles. The agent sets it, and puts it back after a capture |

These variables count for both ways of starting:

| Variable | Effect |
| --- | --- |
| `TELLTALE_ALLOW_MUTATION=1` | The same as `AllowMutation` |
| `TELLTALE_DETECT_CLOUD=1` | The same as `DetectCloud` |
| `OTEL_SERVICE_NAME` | The attribute `service.name`, unless `Service` is set |
| `POD_NAME`, `POD_NAMESPACE`, `POD_UID`, `NODE_NAME`, `CONTAINER_NAME` | Kubernetes attributes, for programs in a pod that sets them |

### Connect to a server

To record a program on another machine, let it connect to a server that both can reach. Make a token as the user that runs the server:

```sh
telltale agents token create shop
```

Then start the program with it:

```sh
TELLTALE_URL=https://telltale.example.com TELLTALE_TOKEN=… ./shop
```

The program appears on the server's **Agents** page. Start captures there. `TELLTALE_URL` can be `http`, `https`, `ws`, or `wss`. Use an encrypted one outside a network that you trust: the token and all records pass through it. [How Telltale reaches an agent](/concepts/agents#how-telltale-reaches-an-agent) has the details.

## Choose what can be recorded

[Profiles](/traces/goprof) and [stacks](/traces/stacks) need nothing more than the agent. For the rest, connect the parts of your program that you want to see.

### HTTP

```go
// Requests that your program serves
http.ListenAndServe(":8080", telltale.Handler(mux))

// Requests that one client sends
client := &http.Client{Transport: telltale.Transport(http.DefaultTransport)}

// Requests of everything that uses the default transport. Call it once, at the start.
telltale.InstrumentDefaultTransport()
```

```sh
telltale run http --agent shop --follow
telltale run http_top --agent shop --duration 30s
```

[http](/traces/http) records finished requests, as `incoming` or `outgoing`. [http_top](/traces/http_top) samples those that are still active. Credential headers and values that look like secrets are masked before a record leaves your program. Only JSON and form bodies are kept.

### Logs

Wrap the handler of the standard `slog` package:

```go
slog.SetDefault(slog.New(telltale.SlogHandler(slog.NewTextHandler(os.Stderr, nil))))
slog.Info("order paid", "logger", "billing", "order", 42)
```

An attribute called `logger` names the logger. Attributes whose name looks like a secret are masked, but the message isn't, so don't write secrets in it. If the agent allows changes, a capture can lower the level of some loggers while it runs. These records also go to your normal log:

```sh
telltale run logs --agent shop --duration 1m
telltale run logs --agent shop --duration 1m --levels billing=DEBUG --allow-mutation
```

For the logger of [`github.com/flanksource/commons`](https://github.com/flanksource/commons), import `sdk/commonslog` instead. It covers all named loggers, also those that are made later:

```go
import _ "github.com/flanksource/telltale/sdk/commonslog"
```

### Spans

Mark a piece of work with a span of its own:

```go
ctx, end := telltale.StartSpan(ctx, "charge card", "order", 42)
err := charge(ctx)
end(err)
```

Pass `ctx` on, so that spans inside it become its children. Attributes are pairs of a name and a value. An error passed to `end` marks the span as failed. While nobody captures [spans](/traces/spans), `StartSpan` does nothing.

#### OpenTelemetry spans

If your program already uses the OpenTelemetry SDK, import the adapter, and a capture gets the spans that you already make. Your exporters stay as they are:

```go
import _ "github.com/flanksource/telltale/sdk/otel"
```

The global tracer provider must be one of the OpenTelemetry SDK, set with `otel.SetTracerProvider`. If it isn't, a capture of spans is refused, also of those from `StartSpan`. For another provider beside the global one, add `telltaleotel.SpanProcessor()` to it, where `telltaleotel` is that same package. Spans that your sampling drops aren't recorded.

To send spans to Telltale all the time, use its [OpenTelemetry receiver](/otlp-receiver) instead. That needs no SDK of ours.

### SQL

SQL is recorded for connections of [`github.com/flanksource/commons-db`](https://github.com/flanksource/commons-db):

```go
import _ "github.com/flanksource/telltale/sdk/commonsdb"
```

```sh
telltale run sql --agent shop --duration 30s
telltale run sql --agent shop --connections orders --min-duration 100ms --duration 30s
```

Without `--connections`, every connection is recorded. `self` is the program's own database. The import also lets [http](/traces/http) record the requests that `commons-db` makes: name the features with `--features`.

For another database library, record a new process with the [PostgreSQL proxy](/proxies/postgres).

### Commands

Commands that your program runs with [`github.com/flanksource/clicky`](https://github.com/flanksource/clicky) are recorded when they end, with the arguments, exit code, duration, and the end of their output. Secrets in arguments and output are masked, and only the names of environment variables are kept:

```go
import _ "github.com/flanksource/telltale/sdk/clicky"
```

```sh
telltale run exec --agent shop --name git --duration 1m
```

### Calls to AI models

Calls made with [`github.com/flanksource/captain`](https://github.com/flanksource/captain) are recorded with the model, tokens, cost, and duration:

```go
import _ "github.com/flanksource/telltale/sdk/captain"
```

```sh
telltale run llm --agent shop --duration 5m
```

Prompts and answers are left out unless you add `--include-prompts` or `--include-responses`.

### Your own records

`telltale.RegisterProbe` adds a probe to the agent. A capture needs a trace kind of the same name on the other side, so this is for programs that extend Telltale itself.

## What it costs, and what can go wrong

| Situation | What happens |
| --- | --- |
| No capture is running | Each request, log record, or span costs a quick check of whether anybody listens |
| A capture of `http` is running | Up to 4 MiB of each body is copied in memory, also with a smaller `--bodies`, which only limits what is sent |
| Records arrive faster than they can be sent | The agent holds 256 records for each capture, drops the next ones, and counts them. Your program never waits |
| A probe fails or panics | That capture ends with an error. The program goes on |
| The server can't be reached | The agent logs it, and tries again after 1 second, then more slowly. Nothing is kept meanwhile |
| The agent can't use a Unix socket, for example because its path is too long | It logs a warning. `telltale` on this machine can't find it, but a connection to a server still works |
| The program exits | Captures end, and keep what they already have |

## Turn it off

- With `sdk/auto`, start the program without `TELLTALE_AGENT` and `TELLTALE_URL`. That is also its default.
- With `telltale.Start`, call `agent.Close()`, or don't call `Start`. The wrappers can stay: without an agent they only pass calls on.
- To offer less, list the allowed `Probes`.
- To remove it, delete the imports and wrappers, and run `go mod tidy`.

Whoever runs as the same user on this machine, or can use the server's API, can record what the agent offers. Records can hold personal data. If that matters in production, turn the agent on only while you need it.

## Run recordings from Go

The root package, `github.com/flanksource/telltale`, does what the command line does: it starts, stops, lists, and serves [runs](/concepts/runs). Add it with `go get github.com/flanksource/telltale@latest`. It needs Go 1.27.5 or later. It is also called `telltale` in code, so name one of them yourself if you import both.

### Record a command

```go
import (
    "github.com/flanksource/telltale"
    "github.com/flanksource/telltale/pkg/datadir"
)

dataDir, err := datadir.Cache() // or a folder of your own
if err != nil {
    return err
}
recording, err := telltale.Start(ctx, telltale.StartOptions{
    DataDir: dataDir,
    Command: []string{"curl", "-sS", "http://example.com"},
    Traces: []telltale.TraceSpec{{
        Kind:   "http",
        Params: json.RawMessage(`{"target":{"seam":"proxy"}}`),
    }},
    TraceRoot: telltale.TraceRootCommand,
})
if err != nil {
    return err
}
result, err := recording.Wait()
```

`Wait` returns when the command has ended. A command that fails isn't an error: look at `result.ExitCode`. `recording.Stop()` ends it earlier, and so does ending `ctx`.

| Option | Meaning |
| --- | --- |
| `Traces` | The captures. `Params` are those in the parameter schema of each [trace kind](/traces/) |
| `PID` | Record this running process, in place of `Command` |
| `Duration` | Stop after this long |
| `Every` | How often to read captures that work with checkpoints, such as `stacks` |
| `TraceRoot` | `TraceRootCommand` runs the command in a process group of its own and records its tree alone. Use it in a program that keeps running. The default records everything under your own process |
| `Stdout`, `Stderr` | Where the command's output goes. By default to files in the run's folder |
| `Connections` | Answers the [connections](/concepts/connections) that captures name. `telltale.OpenConnections()` reads the same ones as the command line |

### List runs

```go
runs, err := telltale.List(telltale.ListOptions{
    DataDir: dataDir,
    Status:  []telltale.Status{telltale.StatusFailed},
    Limit:   10,
})
```

`telltale.Get` describes one run. `telltale.Stop` ends one that this program started.

### Serve runs from your own server

`NewHandler` serves the runs of a data directory, with the [routes](/reference/http-api) that `telltale serve` has under `/api/traces`:

```go
connections, err := telltale.OpenConnections()
if err != nil {
    return err
}
dirs, err := datadir.ConfigDirs()
if err != nil {
    return err
}
// github.com/flanksource/telltale/pkg/definition
definitions, err := definition.NewService(definition.NewStore(dirs), connections)
if err != nil {
    return err
}
handler, err := telltale.NewHandler(telltale.HandlerOptions{
    DataDir:     dataDir,
    Prefix:      "/api/traces",
    Connections: connections,
    Definitions: definitions,
})
if err != nil {
    return err
}
defer handler.Close()

mux.Handle("/api/traces", handler)
mux.Handle("/api/traces/", handler)
```

All four options are required. `Close` stops the runs that the handler started, and waits up to 30 seconds for them.

:::warning
Whoever can reach this handler can run any command on your machine, and read every recording. It refuses requests from other websites, but it doesn't ask who is calling. Put your own authentication in front of it. On `localhost` alone, refuse every `Host` that isn't `localhost` or a loopback address: a website can point its own name at your computer, and the handler can't tell such a page from yours.
:::

To make a start form of your own, `telltale.StartSchema()` returns its JSON Schema and default values. `StartRequest.Options` turns a filled-in form into `StartOptions`, and returns a `*telltale.ValidationError` that names each wrong field.

`traces.Register`, in `github.com/flanksource/telltale/pkg/traces`, adds a trace kind to everything that lists them.
