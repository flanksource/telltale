---
description: Where Telltale keeps recordings, how long each kind stays, and how to back them up, share session state, and free space.
---

# Storage and retention

Telltale keeps what it records in SQLite files in one folder, the data directory. It needs no database server. This page shows what is in the folder, what is deleted when, and how to look after it.

The default is `~/Library/Caches/telltale` on macOS and `~/.cache/telltale` on Linux, or `$XDG_CACHE_HOME/telltale` if you set that. Choose another with `--data-dir`, on every command that reads or records. A cache folder may be cleaned by other tools, so give a server that matters a folder of its own.

## What is in the data directory

| Path | Holds | Stays |
| --- | --- | --- |
| `traces/<run id>` | One run: `run.json`, its records in SQLite, and the output of its command | The 20 newest runs, for up to 30 days |
| `otel/spans` | Received OpenTelemetry spans, read as the run `receiver` | 30 days after they arrive. Change it with `--otlp-retention` |
| `monitor/events.sqlite` | The events of `serve --rules` | Until you delete it |
| `services/victoriametrics` | The metrics database, its program, and its state, for [`prometheus`](/traces/prometheus) captures | Samples for 15 days |
| `victoriametrics/targets` | The targets of running `prometheus` captures | While they run |
| `recordings` | Recordings of the [recording API](#the-recording-api) | 7 days, and 20 GiB in all |

The default cache folder also gets things that `--data-dir` doesn't move, such as Java agents that you attached to local processes (`java`) and Java Development Kits that Telltale downloaded to attach them (`jdks`).

`telltale serve` prints the folders that it uses when it starts.

### The 20 newest runs

When a run ends, Telltale deletes all but the 20 newest runs in that data directory, by the time that they started. This number can't be changed. It counts runs that are still recording, so in a folder where many short runs end, a long one can be deleted while it records. To keep a run:

- Copy its folder somewhere else. With the run under `<copy>/traces`, `telltale records http --run <run id> --data-dir <copy>` still reads it.
- Record it into a data directory of its own.
- Export what you need. See [Read a run](/concepts/runs).

## See what uses space

```sh
telltale storage
```

```text
Store ID                             Status      Records  Kinds                  Size     Rows/s   Queries/s
receiver:v6                          Active      0                               394.1K   No data  No data
trace:laptop20261228T045239Z:v6      Historical  6        http (1), process (1)  744K     0.039    0.006
```

| Status | Meaning |
| --- | --- |
| `Active` | A program is writing to it |
| `Historical` | A finished run, or a receiver that isn't running |
| `Archived copy` | A file in an older format, which Telltale copied into a new one. It isn't read again |

The size includes SQLite's own extra files. The rates are averages of the last five minutes. For their history, for up to 30 days, give a store's ID:

```sh
telltale storage history receiver:v6
telltale storage history receiver:v6 --from 2026-12-28T04:00:00Z --until 2026-12-28T05:00:00Z --json
```

The same is on the **Storage** page of the web workspace, and in the [HTTP API](/reference/http-api#endpoints) under `/api/v1/storage`. It covers runs, received spans, and rule events, but not the metrics database or `recordings`.

## Limit received spans

```sh
telltale serve --otlp --otlp-retention 72h
```

The time counts from when a span arrived, not from when it started. Spans expire only while a receiver runs. There is no limit by size, so watch the first days with `telltale storage`.

## The recording API

`telltale serve --socket` starts another kind of server, which only stores what other programs send it: the output, metrics, and process measurements of their commands. It listens on a Unix socket that only your user can open, and serves no workspace, no runs, and no agents.

The `--recording-` options belong to this server alone. **They have no effect on runs or received spans, or without `--socket`.**

```sh
telltale serve --socket /run/telltale/telltale.sock --data-dir /var/lib/telltale \
  --recording-max-age 72h --recording-max-size 5GB
```

| Option | Default | Effect |
| --- | --- | --- |
| `--socket` | None | The absolute path of the socket |
| `--recording-max-age` | `168h` | Deletes a finished recording this long after it ended. Checked every minute |
| `--recording-max-size` | 20 GiB | Deletes the oldest finished recordings while all of them together are larger |
| `--recording-max-process-size` | 1 GiB | Stops recording the processes of a command once they take this much, so that one command doesn't push out the recordings of others |

A recording that isn't finished is never deleted. If those alone reach the size, new data is refused with `recording capacity reached`. A recording's size includes its process records and SQLite's own files. These are counted once a second, so they can pass a limit by what a second adds. `GET /health` on the socket has the number of recordings, their size, and the limits.

### Send a recording

`POST /recordings` takes one JSON object per line, for as long as the command runs. The first line describes the recording:

```json
{"id":"5f1c09","org":"example","repo":"checkout","phase":"test","sha":"0a1b2c3","started":"2026-12-28T04:00:00Z","group":"/sys/fs/cgroup/system.slice/job.scope","pid":4711,"mask":["the value of a secret"]}
```

| Field | Meaning |
| --- | --- |
| `id` | 2 to 64 digits and letters `a` to `f`. Each ID can be used once |
| `group` | The cgroup of the command, below `/sys/fs/cgroup`. Every process in it is recorded, and in the groups below it, even one that left its parent |
| `pid` | The first process of the command |
| `mask` | The command's secret values, or an empty list if it has none. **Without a list, no processes are recorded**, because the sender may not know that it has to name them |

The lines after it are `{"kind":"stdout","at":"…","text":"…"}`, `stderr` in the same form, and `{"kind":"metrics","metrics":{…}}`. The last one is `{"kind":"finish","result":"success"}`. If the connection ends without it, the recording ends with the reason `producer disconnected`.

### What is recorded of processes

Once a second, the server records the processes of the group as a [`process`](/traces/process) capture. It reads the files, sockets, and connections of a process when it first sees it, then every five seconds, and when the recording ends. It never reads their environment. This needs Linux with cgroup v2, `ps`, and the right to read the processes, which usually means root.

A reading that fails is tried again a second later, and the recording's `reason` says for how long readings failed. After ten in a row, or a failure that can't heal, such as a system without cgroup v2, no more processes are recorded. The same goes for a list of the host's processes that takes longer than five seconds, which counts as a failed reading, and for `--recording-max-process-size`. The output and metrics still are recorded. A process that lives for less than a second can be missed. A process that still ran when the recording ended has no `exitedAt`.

The values in `mask` are replaced with `****` in commands, group names and targets, folders, and file names before anything is stored. The server keeps them in memory while it records, and never stores, logs, or answers them. A value is also found as `ps` prints it, with `?` or an escape for a byte that isn't printable ASCII, by the lines of 8 characters or more in it, URL-encoded, and, from 12 characters on, in Base64. Other forms of it, such as hexadecimal, aren't found. If there are more than 1000 values, if one is longer than 8 KiB, or if they are longer than 256 KiB together, they can't be masked, and no processes are recorded.

What looks like a secret is masked too: a password in a URL, `--npm-token` and other flags and `NAME=value` arguments that are named after a token, password, secret, or key, `-u user:password`, `-p` of a MySQL client, authorization headers, and the tokens of well-known services. `ps` doesn't show where an argument ends, so only the first word of a password with spaces is recognized this way. Name such a password in `mask`. **The output isn't masked**, so mask it before you send it. A command longer than 8 KiB is cut, and its record names it in `truncated`.

### Read a recording

| Request | Answer |
| --- | --- |
| `GET /recordings` | All recordings, newest first |
| `GET /recordings?id=<id>&kind=output&offset=<next>` | A page of the output, or of the metrics with `kind=metrics` |
| `GET /recordings/<id>/trace` | Where the recording's processes are, and whether they are still recorded |
| `GET /recordings/<id>/traces/api/v1/traces/<kind>/seq?stream=<stream>` | The number of the stream's last record, as `{"seq": 42}` |
| `GET /recordings/<id>/traces/api/v1/traces/<kind>/export?format=ndjson&stream=<stream>&afterSeq=<n>&toSeq=<m>` | The records after `n`, up to `m`, one JSON object per line |
| `GET /recordings/<id>/traces/api/v1/traces/kinds` | The kinds of records and their columns |

```json
{"live":true,"process":{"tree":{"kind":"process","stream":"M3Q"},"samples":{"kind":"process_metrics","stream":"M3Q-metrics"},"facets":{"kind":"process_facets","stream":"M3Q-facets"}}}
```

The records of a stream are numbered, and `seq` answers the last number. To follow a recording, ask for `seq` first, and then export from the number that you read up to before (`afterSeq`) to this one (`toSeq`). When a process exits or has a higher peak, its record in `tree` gets a new number, so it is in the next part again, with the same `key`. These requests only read: nothing starts or stops a recording through them.

A refusal is a JSON object with `code` and `error`:

| Status | `code` | Meaning |
| --- | --- | --- |
| 404 | `recording_not_found` | The ID is unknown, or the recording was deleted |
| 404 | `process_capture_unavailable` | The recording's processes couldn't be recorded. `error` says why |
| 404 | `no_process_trace` | The recording has no processes, because an older version made it |
| 404 | `unknown_route` | Not one of the requests above |
| 413 | `window_too_large` | The records asked for take more than 8 MiB. Ask again up to `toSeq`, which the answer names, and then for the rest |

Recordings of older versions keep their output and metrics until they expire. Their process data can't be read any longer.

## Share session state

Each capture of a run has a session, with its start and status. By default, that is kept in the memory of the process that records. With Redis or Valkey, you can still list a run's sessions after that process ends, or from another Telltale process with the same data directory. The records themselves always stay in the data directory.

1. Save a [connection](/concepts/connections) as `connections/session-cache.yaml` in the [global configuration folder](/reference/configuration#folders):

   ```yaml
   apiVersion: mission-control.flanksource.com/v1
   kind: Connection
   metadata:
     name: session-cache
   spec:
     redis:
       url: redis://127.0.0.1:6379
   ```

   If the server has a password, put it in one of the connection's [references](/concepts/connections#keep-credentials-out-of-files), not in the address.

2. Name it in `config.yaml` in the same folder, or in `./.telltale/config.yaml`:

   ```yaml
   sessionStore: connection://session-cache
   ```

3. Use the same connection and data directory for everything that records or reads.

For one command, `--session-store connection://session-cache` takes the place of the file, and `--session-store=` uses memory. If Redis can't be reached, the command or server doesn't start.

On Linux, this needs the file `/etc/machine-id`, which tells machines apart. Container images often don't have it, and then Telltale stops with `session store: read Linux machine ID: open /etc/machine-id: no such file or directory`. Mount a file that stays the same when the container is replaced:

- **Docker:** add `-v /etc/machine-id:/etc/machine-id:ro` to use the ID of the host.
- **Kubernetes:** put a fixed, unique value in a ConfigMap, and mount that key at `/etc/machine-id` with `subPath`. The ID of the node changes if the pod moves, and then the sessions that were saved before aren't found.

Keys stay for up to 30 days. They begin with `telltale:`, a hash of the machine and the data directory, and the run's ID. So machines that share one Redis don't mix, even with the same path. If a process that records ends without cleaning up, the next one that opens the run lists its sessions as `interrupted`, with the reason `owner restarted`.

## Back up

Copying a SQLite file while a program writes to it can give a broken copy. Stop the server and any recording first, and then copy the whole data directory:

```sh
telltale storage --data-dir /srv/telltale
tar -czf telltale-data.tar.gz -C /srv/telltale .
```

If nothing is `Active`, the copy is safe. To restore, stop everything and unpack it into an empty folder.

Back up the [configuration folders](/reference/configuration#folders) too. They have your connections, definitions, policies, and the hashes of tokens, and may have passwords. Telltale has no command for backups.

## Free space

- **One run:** when it isn't recording, delete its folder, `traces/<run id>`.
- **Received spans:** stop the receiver, and delete `otel`.
- **Rule events:** stop the server, and delete `monitor`. With `--enforce-rules`, this also forgets which steps an incident has reached.
- **Metrics:** stop everything that captures `prometheus`, and delete `services/victoriametrics`. It is downloaded again when you need it.
- **Old formats:** delete the older `v<number>` folder, or the `records.sqlite` beside the `v<number>` folders, that `telltale storage` lists as `Archived copy`. You can't go back to an older release with that data then.
- **Session state:** delete the keys that begin with `telltale:` in Redis, or let them expire.

Versions before the data directory kept their files in `./.telltale/traces`, `./.telltale/otel`, and `./.telltale/monitor`. They aren't read any more, so delete the last two. **Look before you delete `./.telltale/traces`:** it's also where your project's [trace definitions](/concepts/definitions) are.
