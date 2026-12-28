---
description: What a run, a capture, and a record are, how to follow and find runs, and where Telltale keeps them.
---

# Runs and records

Everything Telltale records belongs to a **run**. A run starts one or more **captures**, and each capture stores **records**.

```text
run                       telltale trace run --http-proxy --process -- ./server
├── capture: http_proxy   one record per HTTP exchange
├── capture: process      one record per process change or sample
└── process tree          always recorded
```

| Term | Meaning |
| --- | --- |
| Run | One recording: of a command, a running process, or the host. It has an ID, a status, and its own store |
| Kind | What a capture records, such as `http`, `sql`, or `stacks`. See [Trace kinds](/traces/) |
| Capture | One kind, started with its options. A run can have several captures of the same kind |
| Record | One thing a capture saw: a request, a statement, a sample |
| Seam | Where a capture gets its data. See [Seams](/concepts/seams) |

## What a run records

| Run | Command | Ends when |
| --- | --- | --- |
| A command | `telltale trace run --http-proxy -- ./server` | The command exits |
| A running process | `telltale trace attach --sql --http 4242` | You press Ctrl+C, `--duration` passes, or the process exits. The process keeps running |
| The host, or a remote service | `telltale run sql_top --connection connection://orders` | You press Ctrl+C or `--duration` passes |

`telltale run <kind>` starts one kind. `telltale trace run` starts several, or the HTTP proxy if you name none. A [trace definition](/concepts/definitions) saves a set of them under a name.

## Set a capture's options

`telltale run http --mode mitm` sets an option of the one kind. With `telltale trace run`, put the kind first, or give all of its options as JSON:

```sh
telltale trace run --http-proxy-mode mitm --process -- ./server
telltale trace run --trace 'http_proxy:{"mode": "mitm"}' -- ./server
```

Nested options join their names with dashes, such as `--environment-keys`. Options that take names with values have two forms: `--levels worker=debug,api=info` for text, and `--options '{"limit": 100}'` for anything else. `telltale run <kind> --help` lists them all, with their defaults.

## Live and checkpoint captures

Most captures record as things happen. A few, such as `stacks` and `goprof`, read the process at checkpoints instead: every `--every`, and once as an attached run stops.

A checkpoint that fails doesn't stop the run, but the run fails, and its result lists the errors under `checkpointErrors`.

## Name the process

`telltale trace attach` takes a process ID (PID) or a name, such as `telltale trace attach --sql orders-api`. A name means the one process whose executable has it, otherwise the one whose command line contains it. If several match, Telltale lists them. Use `-i` to choose from a list of your processes.

`telltale run <kind>` takes `--pid`, or a command after `--`. In a terminal it opens a form for required options that you leave out, and `-i` opens the full form.

## Follow a run

Every command that starts a run can show its records as they arrive:

| Option | Shows |
| --- | --- |
| `--follow` | Records in the terminal. `--format ndjson` prints one JSON record on each line, and `--format ansi` prints readable text |
| `--tui` | A full-screen monitor with a tab for each kind, and tabs for the command's output and errors |
| `--ui` | A web page on your machine for this run alone, until you press Ctrl+C |

```sh
telltale trace run --follow --format ndjson -- curl -sS https://example.com
```

With `ndjson`, standard output has only records. The command's own output and the summary go to standard error. Each line has `runId`, `kind`, `stream`, `seq`, and `timestamp`, and the kind's own fields under `record`. Sequence numbers count within one stream. Records of several captures are mixed as they arrive, but each stream stays in order. `--sort timestamp` orders the pages that you look back at, not records that arrive late.

In the monitor, press Tab to switch tabs, the arrow keys to scroll, Enter for details, Space to pause, `r` to refresh, and `q` to quit. In lists of records, `s` changes the order and `n` and `p` change the page. Home and End go to the start and end of long output. The monitor stays open when the run ends.

## Find a run

`telltale trace list` shows the newest runs first. Combine its filters:

```sh
telltale trace list --status failed --since 2h
telltale trace list --kind http --query checkout --limit 5
```

`--query` matches the run ID or the command. `--status` takes `running`, `succeeded`, `failed`, `unfinished`, or `standing`, which is for stores such as the [OpenTelemetry receiver's](/otlp-receiver).

## Where runs are kept

Each run has a folder at `traces/<run id>` in the data directory, with its records in SQLite and a `run.json` that describes it. Telltale keeps the 20 newest runs, for up to 30 days: see [Storage and retention](/server/storage). Set the data directory with `--data-dir`. The default is `$XDG_CACHE_HOME/telltale`, or your system's cache directory.

Read a run while it records or afterwards:

```sh
telltale trace list
telltale records http --run <run id>
telltale trace replay <run id> --ui
```

Over HTTP, `GET /api/traces/<run id>/records` has the records of every capture. It returns 100 at a time, or up to 500 with `limit`, and `kind` and `stream` narrow it. `follow=1` keeps sending new ones, and `format=ndjson` with it sends one JSON record on each line. See the [HTTP API](/reference/http-api#read-records).

The captures that you start over HTTP are checked and labeled as a trace definition with the name `adhoc`. In the counts of `telltale storage`, a query is one command or request that reads records, counted once for each store that it reads.

If the server or the `--tui` monitor runs the command, its output is in `stdout.log` and `stderr.log` in the same folder. A run's ID is the short name of your machine and the time it started: see [Replay recorded traces](/replay).

## Record Telltale's own requests

To see the HTTP requests that Telltale itself sends, add `-Phttp.har=<path>` to any command. It writes them to that file as an HTTP Archive (HAR).

## Sensitive data

Records can hold what your application sent and received. Telltale masks values that look like secrets and always blanks credential headers, but request bodies and SQL text can still contain personal data. **It doesn't mask the command line or the command's output.** The command line is in `run.json`, in the record store, and in the list of runs, so don't put a password or token in a command's arguments. Use an environment variable or a file. Protect the data directory as you would the application's own logs.
