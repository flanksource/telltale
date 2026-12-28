---
description: Follow one Java application's CPU, memory, garbage collection, and busiest threads in the terminal or the browser.
---

# JVM Top

Monitor one Java virtual machine (JVM) from a terminal or the web. JVM Top reads the agent's existing metrics and thread operations; install or deploy an agent first. With one discovered Java agent, no selector is needed. Otherwise, `--agent` accepts its ID, service, pod, process ID (PID), or another unique short name.

```sh
telltale jvm top
telltale jvm top --agent orders --every 2s
telltale jvm top --agent orders --server http://localhost:8080
telltale jvm top --agent orders --once --format json
```

## Command options

`--every` sets the refresh delay after each completed sample (default 2s, minimum 1s). `--once` prints one snapshot and exits. Redirected output and structured formats also read one snapshot. `--server` samples through a running Telltale hub and uses `TELLTALE_API_TOKEN` for authenticated hubs.

## Terminal keys

| Key | Does |
| --- | --- |
| Arrows, `j`, `k` | Select a thread |
| `s`, `S` | Change the sort column, reverse the order |
| `/` | Filter. Enter keeps the filter, and Esc clears it |
| `P`, Space | Pause or resume |
| `d`, Enter | Show the selected thread's stack |
| `?` | Show help |
| `q` | Quit |

In a stack, the arrows scroll, Esc or `d` closes it and stays paused, and `P` or Space resumes. Threads that exit before inspection produce an explicit error.

## Web dashboard

Open `/jvm/{agent}`, or choose JVM diagnostics from the Agents page. The Dashboard is the default tab and replaces the former Top and Metrics tabs; `/jvm/{agent}/top` no longer exists. It reads one snapshot and then follows the same sample stream as `GET /api/v1/jvm/top?agent=…&follow=1`, so every region updates together, about every two seconds:

- A strip of process CPU, load average, heap, and non-heap tiles, and a count of threads by state. A deadlock appears above the workspace, naming each deadlocked thread.
- Trend charts of memory pools, CPU and load, garbage collection time, and server connector threads. Their history is the frames this browser tab has received, kept for up to an hour (at most 240 samples), and is empty again after a reload or a change of tab. Nothing polls the JVM for trends. A sample where the JVM did not report a value, such as process CPU, is a gap in its chart (the legend reads "no data") rather than a zero.
- Runtime, garbage collectors, memory pools, server connectors, and data source pools.
- Hottest threads: the ten busiest threads by sampled CPU. A thread with no CPU sample is not ranked, and neither are the threads telltale's Java agent starts (all named `telltale-…`) or those of other diagnostics tools such as Arthas. A row opens the Threads tab at that thread (`/jvm/{agent}/threads?thread={id}`), where stacks, locks, and filters live; so does a thread named in a deadlock.

The panes can be resized, collapsed, or maximized, and the layout is remembered per agent in the browser. The Dashboard keeps nothing in the URL. Pause stops the stream and keeps the last snapshot on screen; Resume live reconnects. The stream also stops while the browser tab is hidden and resumes when it is shown again, unless it was paused. A frame that fails validation, or a stream that drops, leaves the last snapshot on screen marked Stale beside an error with a Retry action. Returning to the Dashboard shows the last frame it had, marked Stale and kept out of the trends, until a fresh frame arrives.

Process CPU is a percentage of the JVM's available processor capacity; thread CPU is a percentage of one core, sampled over 200ms. Garbage collector counts and times are lifetime totals. Unavailable values remain unavailable; unbounded memory pools have no artificial maximum. This view does not enable CPU timing, force garbage collection, instrument methods, or record history.

## HTTP API

`POST /api/v1/jvm/top` accepts `agent`, `once`, and `format: "json"` and always returns one snapshot in a command response. Its `output` string contains a frame with `agentId`, `sampledAt`, `metrics`, and `threads`; the generated OpenAPI includes the `JVMTopFrame` schema. Sampling and stack reads share the existing API authentication rules.
