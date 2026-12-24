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
| Run | One recording: of a command, a running process, or the host. It has an ID, a status and its own store |
| Kind | What a capture records, such as `http`, `sql` or `stacks`. See [Trace kinds](/traces/) |
| Capture | One kind, started with its options. A run can have several captures of the same kind |
| Record | One thing a capture saw: a request, a statement, a sample |
| Seam | Where a capture gets its data. See [Seams](/concepts/seams) |

## What a run records

| Run | Command | Ends when |
| --- | --- | --- |
| A command | `telltale trace run --http-proxy -- ./server` | The command exits |
| A running process | `telltale trace attach --sql --http 4242` | You press Ctrl+C, `--duration` passes, or the process exits. The process keeps running |
| The host, or a remote service | `telltale run sql_top --connection connection://orders` | You press Ctrl+C or `--duration` passes |

`telltale run <kind>` starts one kind. `telltale trace run` starts several. A [trace definition](/concepts/definitions) saves a set of them under a name.

## Live and checkpoint captures

Most captures record as things happen. A few, such as `stacks` and `goprof`, read the process at checkpoints instead: every `--every`, and once as an attached run stops.

## Where runs are kept

Each run has a folder at `traces/<run id>` in the data directory, with its records in SQLite and a `run.json` that describes it. Telltale keeps the 20 newest runs. Set the data directory with `--data-dir`. The default is `$XDG_CACHE_HOME/telltale`, or your system's cache directory.

Read a run while it records or afterwards:

```sh
telltale trace list
telltale records http --run <run id>
telltale trace replay <run id> --ui
```

## Sensitive data

Records can hold what your application sent and received. Telltale masks values that look like secrets and always blanks credential headers, but request bodies and SQL text can still contain personal data. Protect the data directory as you would the application's own logs.
