import { useEffect, useId, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Button, DetailEmptyState, Loading, Workspace, type WorkspacePaneSpec } from "@flanksource/clicky-ui/components";
import { Badge, DataTable, StatStrip, TimeseriesPanel, type BadgeTone, type DataTableColumn, type StatStripItem, type TimeseriesSeries } from "@flanksource/clicky-ui/data";
import { UiPause, UiPlay } from "@flanksource/clicky-ui/icons";
import { DeadlockCallout, GcSummary, MemoryPools, PoolMetricsTable, ProcessTiles, RuntimeInfo, countThreadStates, isDiagnosticsAgentThread, type JvmMetrics as Metrics, type JvmThread, type JvmThreadsSnapshot } from "@flanksource/clicky-ui/jvm";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { useSnapshotQuery } from "../monitoring/useSnapshotQuery";
import { jvmHref } from "./diagnostics";
import { appendSnapshot, metricPoints, parseFrame, trendPanels, type Frame } from "./metrics";

const HOTTEST_THREADS = 10;
const THREAD_STATES = [["RUNNABLE", "Runnable"], ["BLOCKED", "Blocked"], ["WAITING", "Waiting"], ["TIMED_WAITING", "Timed waiting"]] as const;
const STATE_TONE: Record<string, BadgeTone> = { RUNNABLE: "success", BLOCKED: "danger", WAITING: "info", TIMED_WAITING: "info", NEW: "warning" };

async function readFrame(agent: string, signal: AbortSignal): Promise<Frame> {
  const response = await fetch("/api/v1/jvm/top", { method: "POST", headers: { "Content-Type": "application/json", Accept: "application/json" }, body: JSON.stringify({ agent, once: true, format: "json" }), signal });
  const text = await response.text();
  if (!response.ok) throw new Error(`JVM Top (${response.status}): ${text}`);
  const result = JSON.parse(text) as { success: boolean; output?: string; error?: string };
  if (!result.success || !result.output) throw new Error(`JVM Top: ${result.error ?? "missing snapshot"}`);
  return parseFrame(JSON.parse(result.output));
}

const subscribeVisibility = (listener: () => void) => { document.addEventListener("visibilitychange", listener); return () => document.removeEventListener("visibilitychange", listener); };
const tabVisible = () => document.visibilityState !== "hidden";

/** The server samples every two seconds (`jvm_top_follow.go`): a frame older than that when the view opens is left over from an earlier visit. */
const STREAM_CADENCE_MS = 2000;

/** The live frame: one read, then the SSE stream. Nothing is requested while the user has paused or the browser tab is hidden. */
function useTopFrame(agent: string) {
  const client = useQueryClient();
  const visible = useSyncExternalStore(subscribeVisibility, tabVisible);
  const [paused, setPaused] = useState(false);
  const [openedAt] = useState(Date.now);
  const key = useMemo(() => ["jvm-top", agent], [agent]);
  const hasSnapshot = client.getQueryData(key) !== undefined;
  const query = useSnapshotQuery<Frame, unknown>({
    key, read: ({ signal }) => readFrame(agent, signal), merge: (_previous, change) => parseFrame(change),
    enabled: visible && (!paused || !hasSnapshot), stream: visible && !paused ? `/api/v1/jvm/top?${new URLSearchParams({ agent, follow: "1" })}` : null,
  });
  useEffect(() => { if (!visible || (paused && hasSnapshot)) void client.cancelQueries({ queryKey: key }); }, [visible, paused, hasSnapshot, client, key]);
  const carried = query.data !== undefined && query.dataUpdatedAt < openedAt - STREAM_CADENCE_MS;
  return { query, paused, setPaused, carried };
}

/**
 * Trend panels over the frames received so far (up to an hour). Each frame is appended to the history and the panels re-read it,
 * which is a read of memory: the JVM is asked for nothing but the frames the stream already delivers.
 * A frame carried over from an earlier visit is shown but not recorded: it is not a sample of this view.
 */
function useTrends(metrics: Metrics | undefined, record: boolean) {
  const client = useQueryClient();
  const identity = useId();
  const history = useRef<Metrics[]>([]);
  useEffect(() => {
    if (!metrics || !record) return;
    history.current = appendSnapshot(history.current, metrics);
    void client.invalidateQueries({ predicate: query => query.queryKey[0] === "timeseries" && query.queryKey[1] === "load" && String(query.queryKey[2]).startsWith(identity) });
  }, [client, identity, metrics, record]);
  return useMemo(() => (metrics ? trendPanels(metrics) : []).map(panel => ({
    title: panel.title,
    series: panel.series.map<TimeseriesSeries>(metric => {
      const id = `${identity}/${metric.id}`;
      return { id, label: metric.label, unit: metric.unit, load: async () => ({ id, points: metricPoints(history.current, metric) }) };
    }),
  })), [metrics, identity]);
}

type HotThread = { id: number; name: string; state: string; cpuPercent: number };

/** Every thread telltale's Java agent starts is named `telltale-…` (Session, Agent, Hub, HttpListener, DiagAgent, ObserverRuntime under `sdk/java`). */
const TELLTALE_THREAD_PREFIX = "telltale-";
const isAgentThread = (name: string) => name.startsWith(TELLTALE_THREAD_PREFIX) || isDiagnosticsAgentThread(name);

/** The busiest threads by sampled CPU. A thread without a sample is not ranked (it is not idle), nor is a thread a diagnostics agent started for itself. */
function hottestThreads(threads: JvmThread[]): HotThread[] {
  return threads
    .flatMap(thread => (thread.cpuPercent === null || isAgentThread(thread.name) ? [] : [{ id: thread.id, name: thread.name, state: thread.state, cpuPercent: thread.cpuPercent }]))
    .sort((a, b) => b.cpuPercent - a.cpuPercent || a.id - b.id)
    .slice(0, HOTTEST_THREADS);
}

const HOT_COLUMNS: DataTableColumn<HotThread>[] = [
  { key: "name", label: "Thread", grow: true, minWidth: 110, sortable: false, render: (_name, row) => <span className="truncate" title={`Thread ${row.id}`}>{row.name}</span> },
  { key: "state", label: "State", minWidth: 100, shrink: true, sortable: false, render: (_state, row) => <Badge tone={STATE_TONE[row.state] ?? "neutral"} size="sm">{row.state}</Badge> },
  { key: "cpuPercent", label: <span title="Percent of one core, sampled over 200 ms">CPU</span>, minWidth: 60, shrink: true, align: "right", sortable: false, render: (_cpu, row) => <span className="tabular-nums">{row.cpuPercent.toFixed(1)}%</span> },
];

function HottestThreads({ threads, onSelect }: { threads: JvmThreadsSnapshot; onSelect: (id: number) => void }) {
  const rows = hottestThreads(threads.threads);
  const empty = threads.cpuTimeEnabled ? "No thread has a CPU sample yet." : "This JVM does not report per-thread CPU time, so threads cannot be ranked.";
  return <div role="region" aria-label="Hottest threads" className="min-w-0">
    {rows.length === 0 ? <DetailEmptyState label={empty} /> : <DataTable<HotThread> data={rows} columns={HOT_COLUMNS} getRowId={row => String(row.id)} onRowClick={row => onSelect(row.id)}
      persistColumnWidths={false} persistColumnVisibility={false} hideableColumns={false} showHeaderFilters={false} emptyMessage="No threads" />}
  </div>;
}

function ThreadStateStrip({ threads }: { threads: JvmThreadsSnapshot }) {
  const counts = countThreadStates(threads.threads);
  const others = [...counts].filter(([state]) => !THREAD_STATES.some(([known]) => known === state));
  const items: StatStripItem[] = [
    { label: "Threads", value: threads.threads.length, ...(threads.cpuTimeEnabled ? {} : { sub: "CPU timing off" }) },
    ...THREAD_STATES.map(([state, label]) => ({ label, value: counts.get(state) ?? 0, ...(state === "BLOCKED" && counts.has(state) ? { tone: "warning" as const } : {}) })),
    ...others.map(([state, count]) => ({ label: state, value: count })),
  ];
  return <StatStrip items={items} />;
}

function PoolSection({ title, pools }: { title: string; pools: Metrics["connectors"] }) {
  return pools.length === 0 ? null : <section className="space-y-2"><h3 className="text-sm font-medium">{title}</h3><PoolMetricsTable label={title} pools={pools} /></section>;
}

type Trend = ReturnType<typeof useTrends>[number];

function dashboardPanes({ frame, trends, onSelect }: { frame: Frame; trends: Trend[]; onSelect: (id: number) => void }): WorkspacePaneSpec[] {
  const { metrics, threads } = frame;
  return [
    { id: "trends", label: "Trends", location: "center", collapsible: false, contentClassName: "p-3", content: <div className="grid grid-cols-[repeat(auto-fit,minmax(22rem,1fr))] gap-3">{trends.map(trend => <TimeseriesPanel key={trend.title} className={trend.series.length > 4 ? "col-span-full" : ""} title={trend.title} series={trend.series} range="1h" refreshMs={0} height={130} />)}</div> },
    { id: "threads", label: "Hottest threads", location: "right", width: 360, minWidth: 320, height: 400, content: <HottestThreads threads={threads} onSelect={onSelect} /> },
    { id: "runtime", label: "Runtime", location: "right", width: 360, minWidth: 320, height: 340, contentClassName: "p-3", content: <RuntimeInfo runtime={metrics.runtime} /> },
    { id: "gc", label: "Garbage collection", location: "right", width: 360, minWidth: 320, height: 170, contentClassName: "p-3", content: <GcSummary collectors={metrics.garbageCollectors} /> },
    { id: "pools", label: "Memory pools", location: "bottom", height: 400, contentClassName: "space-y-3 p-3", content: <>
      <MemoryPools memory={metrics.memory} className="grid grid-cols-[repeat(auto-fit,minmax(14rem,1fr))] gap-3" />
      <div className="grid grid-cols-[repeat(auto-fit,minmax(20rem,1fr))] gap-3"><PoolSection title="Server connectors" pools={metrics.connectors} /><PoolSection title="Data sources" pools={metrics.dataSources} /></div>
    </> },
  ];
}

function DashboardBody({ agent, frame, carried }: { agent: string; frame: Frame; carried: boolean }) {
  const { navigate } = useRouter();
  const trends = useTrends(frame.metrics, !carried);
  const openThread = (id: number) => navigate(jvmHref(agent, "threads", { thread: String(id) }));
  const panes = dashboardPanes({ frame, trends, onSelect: openThread });
  return <>
    <ProcessTiles metrics={frame.metrics} />
    <ThreadStateStrip threads={frame.threads} />
    <DeadlockCallout deadlocked={frame.threads.deadlocked} threads={frame.threads.threads} onSelect={openThread} />
    <Workspace panes={panes} storageKey={`telltale.jvm.${agent}.dashboard`} className="min-h-[1100px] flex-1 rounded-md border" />
  </>;
}

function Dashboard({ agent }: { agent: string }) {
  const { query, paused, setPaused, carried } = useTopFrame(agent);
  const frame = query.data;
  const retry = () => void query.refetch();
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-3 overflow-auto p-3">
    <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
      <Button size="sm" variant="outline" onClick={() => setPaused(!paused)}>{paused ? <UiPlay className="mr-1" /> : <UiPause className="mr-1" />}{paused ? "Resume live" : "Pause"}</Button>
      {frame && <span>{frame.agentId} · sampled {new Date(frame.sampledAt).toLocaleTimeString()}</span>}
      {paused && <Badge tone="info">Paused</Badge>}
      {frame && (query.error || carried) && <Badge tone="warning">Stale</Badge>}
    </div>
    {query.error && <InlineError title={frame ? "Refresh failed" : "JVM Top unavailable"} error={query.error} onRetry={retry} retrying={query.isFetching} />}
    {!query.error && !frame && <Loading label="Reading JVM Top…" />}
    {frame && <DashboardBody agent={agent} frame={frame} carried={carried} />}
  </div>;
}

/** `/jvm/:agent`: one live dashboard of the JVM, fed by the Top frame stream. Threads are inspected on the Threads tab. */
export function JvmDashboard({ agent }: { agent: string }) {
  return <Dashboard key={agent} agent={agent} />;
}
