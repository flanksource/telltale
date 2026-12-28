---
description: Install Telltale, start its server, and record your first command.
---

# Quick start

In a few minutes, you install Telltale, record the HTTP request of a command, and look at it in the web workspace. You need macOS or Linux, and `curl`.

## 1. Install Telltale

For a Mac with Apple silicon:

```sh
curl -fsSL https://github.com/flanksource/telltale/releases/latest/download/telltale_darwin_arm64.tar.gz | tar -xz telltale
sudo mv telltale /usr/local/bin/
telltale --version
```

For other systems, and to verify the download, see [Install Telltale](/install).

## 2. Start the server

```sh
telltale serve
```

It prints where it stores things, and then its address:

```text
Telltale API: http://127.0.0.1:8080
```

Open `http://localhost:8080`. If the port is taken, choose another with `--port`. Only this computer can reach the server.

## 3. Record a command

In another terminal, run a command under Telltale:

```sh
telltale run http_proxy --mode mitm -- curl -sS -o /dev/null https://example.com
```

Telltale starts a proxy for the command, and decrypts what goes through it. When the command ends, it prints a summary with the run's ID:

```text
Run laptop20261228T045929Z · 1.3s · curl -sS -o /dev/null https://example.com exited 0
  http_proxy · bytes_in 0 · bytes_out 0 · 1 records · durationMs 56.192 · entries 1 · errors 0 · tunnelled 0 · telltale records http_proxy --run laptop20261228T045929Z
```

## 4. Look at the recording

Your run is in the **Overview** of the web workspace. Open it, and then its **Captures**. In a terminal, use the command that the summary ends with, or list the runs:

```sh
telltale trace list
telltale records http_proxy --run <run id>
```

If a run has no records, see [Troubleshooting](/troubleshooting#a-run-has-no-records).

## 5. Clean up

Press Ctrl+C to stop the server. Your run stays on disk until 20 newer ones replace it. To see how much space the recordings use, run `telltale storage`.

## Next steps

- Record a process that is already running: `telltale trace attach -i` lets you choose it from a list.
- Record several things at once, such as `telltale trace run --http-proxy --process -- ./server`. `telltale explain` lists every [trace kind](/traces/), and `telltale explain http` shows the options and fields of one.
- Record your own command's [HTTP requests](/proxies/http), [PostgreSQL statements](/proxies/postgres), or [calls to AI services](/proxies/ai).
- Learn what [runs and records](/concepts/runs) are, and [where captures get their data](/concepts/seams).
- Find your way around the [web workspace](/web-ui).
- Keep the server running [as a service](/server/), and decide [how long recordings stay](/server/storage).
- [Receive OpenTelemetry traces](/otlp-receiver) from an instrumented application.
