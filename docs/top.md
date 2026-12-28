---
description: See which tools use your machine's CPU and memory now, find why a process is hot, and follow what is active in a capture, sample by sample.
---

# Top views

Use a top view to see what is active now, with the largest first. Telltale has one for each question:

| You want to see | Use |
| --- | --- |
| Which tools use this machine's CPU, memory, disk, and network | [`telltale top`](#processes-by-tool), or the **Top** page of the [web workspace](/web-ui) |
| Which functions or system calls keep one process busy | [`telltale profile`](#find-why-a-process-is-hot) |
| What a database, JVM, search cluster, or profile is doing | The [Top view of a capture](#top-views-of-captures) |
| One Java application's threads and memory | [JVM Top](/jvm-top) |

## Processes by tool

`telltale top` sorts every process on the machine into the tool that owns it, and shows what each tool uses. It updates every two seconds, or as often as `--every` says.

```sh
telltale top                                   # live, nothing kept
telltale top --groups claude,vitest --sort mem # only these groups, and those under them
telltale top --all                             # also the processes that no tool owns
telltale top --once --format json              # one frame, then exit
telltale top --record --duration 10m           # keep it as a run
```

### How processes are grouped

A process that matches a rule starts a group, under the group of its nearest ancestor that has one. For example, a `go test` that gavel runs for a Claude session shows as `cmux ▸ claude ▸ gavel ▸ go-test`. Every other process joins the group of its nearest ancestor. A process that matches the same rule as that group joins it too, so Chrome's helpers are part of Chrome.

Each group shows the total of itself and the groups under it. It also shows its Git checkout and branch, its Claude or Codex session, its cmux workspace, and what started it.

On macOS, a Homebrew service that no rule matches is a group of its own, and so is an app in an `Applications` folder with all of its helpers. The processes that no tool owns are under `other` for yours, and under `system` for those of root and system accounts. The kernel isn't a process, so its time shows only in the CPU total of the machine.

What started a group is its `origin` in JSON output:

| Source | Means |
| --- | --- |
| `brew-service` | A Homebrew service that launchd runs |
| `brew` | A program in Homebrew's folder |
| `app` | An application that you opened |
| `apple` | A program that is part of macOS |
| `launchd` | Any other launchd job |

Change the grouping with `--group-by`, or press `b`:

| Value | Groups by |
| --- | --- |
| `tree` (default) | Tools, as described earlier |
| `repo` | Git repository. Linked worktrees count as one repository |
| `worktree` | Each checkout, with its branch |
| `claude-session` | Claude session. A tool belongs to its ancestor's session |
| `slots` | The gavel slot pool that each gavel process holds or waits for |

Groups without the information that a grouping needs are under `Unattributed`.

Telltale finds a session in the agent's environment, in its command line (`--session-id` or `--resume`), or for Codex in the session file that it has open. The session's title comes from its transcript, which is read again once a minute if it changed. The titles of cmux workspaces come from `cmux tree`.

### Add your own groups

The [built-in rules](https://github.com/flanksource/telltale/blob/main/pkg/tracing/groups/catalog.yaml) cover AI agents, test runners, browsers, build tools, and package managers. Put your own in `./.telltale/groups.yaml` or `~/.config/telltale/groups.yaml`, or name a file with `--catalog`. Yours are tried first:

```yaml
groups:
  - name: acme-api          # a new rule
    kind: service           # agent, browser, test, build, tool, service, or app
    target: positional      # what the group runs against: positional, session, or a flag such as --session
    match:                  # any one match, but a match needs all of its fields
      - exec: [acme-api]    # patterns for the program's file name
      - contains: ["/acme/bin/api.js"]
        exclude: [" --dry-run"]
  - name: gopls             # a built-in rule
    disabled: true
```

A rule with the name of a built-in one replaces it. `skipAncestry: true` is for a runner that publishes which processes its tasks run, as gavel does: those processes go under their task, even when they aren't its descendants.

### Use the keyboard

| Key | Does |
| --- | --- |
| Up, Down, `j`, `k` | Select a group. `g` and `G` go to the first and last |
| Left, Right, Space | Close or open a group |
| Enter | List the selected group's own processes |
| `f` | List the processes of the group, and of every group under it, in a pane |
| `s`, `S` | Change the sort column, reverse the order |
| `/` | Filter by name, command, repository, owner, or launchd label |
| `b` | Change the grouping |
| `o` | Show or hide the processes that no tool owns |
| `n` | Read network use |
| `P` | Pause or resume |
| `d` | Show details, and pause |
| `?` | Show help |
| `q` | Quit |

If the output isn't a terminal, `telltale top` prints one frame.

### What the numbers mean

- **CPU** is a percentage of one core, so it can be more than 100%. The title shows how much Telltale itself uses.
- **RSS** is resident memory: what the process has in physical memory.
- **Compressed** and **Swap** depend on the system. Linux reports swap for each process. macOS reports compressed and swapped pages together, as compressed, by their size before compression.
- **Network** needs `--net` and macOS. It reads `nettop`, which uses more than one core.
- A dash means that a value wasn't measured. It doesn't mean zero. In JSON, `memoryError` says why memory couldn't be read, and `overhead` is what Telltale itself uses.

A process is marked as a **hog** when it uses more than 25% of all cores, has more than 25% of physical memory in RSS or compressed memory, or uses more than 25% of swap. Hogs and their groups stay at the top until 120 seconds after the last such sample, whichever sort you choose. JSON output and recordings have those times under `hogs`.

### Watch gavel's tests

A gavel group shows what its process is doing: a row for each group of tasks, with a progress bar and failures, and a row for each running task. In the bar, `█` is finished, `▓` failed, `▒` running, and `░` waiting. The row also shows the slots that gavel holds (`●global`) or waits for (`⧗acme`). The `SLT` line at the top adds up every pool.

### Stop or slow down a process

Press Enter to list a group's processes, then `[` or `]` to choose one. Press `x` to ask it to stop (SIGTERM), or `r` to lower its priority (a nice value of 10). Confirm with `y`.

On the web page of a process, use **Terminate**, **Force kill**, or **Renice…**. You need the operating system's permission for the process. Telltale refuses if the process has exited and another now has its ID, and never acts on process 1 or on itself.

To do this automatically, use [resource monitoring rules](/rules).

### Record it

Nothing is kept unless you use `--record`, which starts a [`process`](/traces/process) run of the machine. Find it with `telltale trace list --kind process`, and replay it on the **Recorded** tab of the **Top** page. You can change the grouping while you replay, except to `repo` for recordings by older versions, which don't have that information.

### Link to a view

The **Top** page keeps its view in the URL, so you can bookmark or share it: `topTab`, `topRun`, `topSort`, `topDir`, `topQ`, `topGroupBy`, `topKind`, `topScope`, `topOther`, and `topNet`. A process page uses `procSort`, `procDir`, `procQ`, and `procKey`.

### Read it over HTTP

| Route | Returns |
| --- | --- |
| `GET /api/top?all=true&net=true` | The groups, and what the machine uses |
| `GET /api/top/processes` | Processes: `name=` for a program, `pid=` for a process and all under it, or `q=` for a search |
| `GET /api/top/facets?pid=` | One process's context, environment with secrets masked, open files, sockets, ports, and connections |
| `POST /api/top/action` | Nothing (`204`), after it acts on one process |

The server's network rates come from connections that are open in two samples in a row, so short ones can be missed. The server samples only when someone asks. It slows down if it would use more than 1% of one core over a minute, and `polling.minimumIntervalMs` in the first two answers says how often you can ask.

An action takes the process's `key` from the answers, as JSON:

```json
{"key": "123@1793000000", "action": "renice", "nice": 10}
```

| `action` | Also takes |
| --- | --- |
| `terminate` | Nothing. It sends SIGTERM |
| `signal` | `signal`: `SIGHUP`, `SIGINT`, `SIGTERM`, or `SIGKILL` |
| `renice` | `nice`, from -20 to 19. With `lowerOnly: true`, a process that already has a lower priority keeps it |

A `400` means that the request is wrong, `403` that the operating system refused, and `409` that the process changed. Requests from other websites are refused.

## Find why a process is hot

`telltale profile` ranks the functions of one process by the CPU that they use. It records nothing:

```sh
telltale profile 1234
telltale profile 1234 --seconds 10 --format json
```

It uses the best source that the process has, and tells you which one, and why better ones weren't available:

| Process | Source | Measures |
| --- | --- | --- |
| Has the Telltale Go agent | The agent | CPU time |
| Go | Its [gops agent](https://github.com/google/gops), which always takes 30 seconds | CPU time |
| Java | Flight Recorder, with `--attach` | Samples of threads that run Java code |
| Node.js | V8's profiler, with `--attach` | Samples of the main thread |
| Python or Ruby | [py-spy](https://github.com/benfred/py-spy) or [rbspy](https://github.com/rbspy/rbspy), if it is on your `PATH` | Samples of busy threads |
| Any other | `perf` on Linux, `sample` on macOS | CPU time on Linux, samples by the clock on macOS |

By default, Telltale only reads the process. `--attach` also allows the sources that change it, and undoes the change afterwards.

:::warning
For Node.js, `--attach` opens the debugger on `127.0.0.1:9229` until the profile ends. Any program on your machine can use it to run code in the process.
:::

On Linux, `perf` needs `CAP_PERFMON` if `kernel.perf_event_paranoid` is over 2, as on Debian and Ubuntu. In a container, the seccomp profile must also allow `perf_event_open`.

### System calls

`--syscalls` ranks the system calls of a Linux process instead: how often it makes each, the total and average time, and errors. The time includes waiting, so `epoll_wait` or `futex` at the top doesn't mean that the process uses the CPU.

This uses `perf trace`, which usually needs root. `--attach` also allows `strace`, which stops the process at every call and can make it many times slower. On macOS, only `dtrace` can count system calls, and Telltale doesn't run it.

## Top views of captures

These captures have a Top view: `sql_top`, `sql_plancache`, `process`, `goprof`, `jvm_jfr`, `prometheus`, `stacks`, and `query`. So do [http_top](/traces/http_top), [jms_top](/traces/jms_top), and [opensearch_top](/traces/opensearch_top).

A Top view shows one complete sample at a time. An empty sample clears the view, and a sample that was interrupted isn't shown. **History** and JSON exports keep every row. A recording without information about complete samples says "complete samples unavailable", and you can still read it in **History**.

Each view starts with its own order: SQL activity by elapsed time, the plan cache by CPU in the interval, processes by CPU, and stacks by waiting time. Prometheus combines the latest scrape of each endpoint. A query keeps the columns, filters, and order of its profile.

### Start a capture

Use `-i` or `--interactive` to fill a command's arguments in a form before it runs. Saved connections appear in the Connection chooser, limited to the types that kind accepts: PostgreSQL and SQL Server for `sql_top`, and SQL Server for `sql_plancache`. Existing flags and arguments prefill the form. Tab moves between fields, Enter edits a field, Ctrl+S submits, and Ctrl+C cancels before capture starts. The **Arm captures** page of the web workspace offers the same options and connections.

```sh
telltale run sql_top -i
telltale run sql_top -i --duration 30s --poll 2s
telltale run sql_plancache -i
```

### Read recorded samples

```sh
telltale records sql_top --run <run-id> --view top --filter 'elapsedMs=>1s' --limit 20
telltale records sql_top --run <run-id> --view top --frame <sample-id> --sort elapsedMs --desc --json
telltale trace replay <run-id> --tui
telltale trace replay <run-id> --ui
```

### Web viewer

Open a run's **Top** tab, which has a tab for each sampled capture, and choose a source, sample, and metric. CPU profiles are flame graphs, and memory is a treemap. Process graphs add up each process once through its groups. Resident memory is the sum of what the processes report, not the physical memory in use.

Search, column filters, metric, zoom, sample, sort, and selected row are saved in the URL. When you pause, change the page, or open a row, the view stays on that sample. Use **Resume live** to return to the newest one.

SQL details include the SQL to copy, and the blocker if it is in the same sample. If the blocker isn't there, the view says so.

### Terminal keys

| Key | Does |
| --- | --- |
| `s`, `S` | Change the sort column, reverse the order |
| `/` | Search |
| `f` | Filter with `column=expression` |
| `m`, `o`, `c` | Change the metric, the source, or the capture |
| `p`, `n` | Go to the previous or next sample |
| Enter | Open details, and stay on that sample |
| `b` | Go to the blocker |
| `h` | Open **History** |
| `r` | Resume live |
| `?` | Show help |

### HTTP API

The records route accepts `view=frames` to list completion metadata and `view=top` with `frame`, `source`, `metric`, `q`, repeatable `filter`, `where`, `sort`, `desc`, `limit`, and `cursor`. Its Top response includes `selection`, the exact frame selection to send when continuing a page or freezing multiple endpoint samples. `Accept: application/schema+json` with `view=top` returns the same column contract that reads use. SQL measurements that aren't available are null, and a measured zero stays zero.
