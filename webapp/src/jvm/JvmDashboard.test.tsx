import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { errorCardOf } from "../test/errorCard";
import { JvmDashboard } from "./JvmDashboard";
import { parseFrame } from "./metrics";

// jsdom lays nothing out, so ResponsiveContainer measures 0×0 and recharts draws no chart. These doubles report the rows each chart is given instead; the rest of recharts is the real library.
vi.mock("recharts", async importOriginal => {
  const { createElement } = await import("react");
  const chart = (kind: string) => ({ data }: { data: unknown[] }) => createElement("pre", { "data-chart": kind }, JSON.stringify(data));
  return { ...await importOriginal<Record<string, unknown>>(), ResponsiveContainer: ({ children }: { children: unknown }) => children, AreaChart: chart("area"), LineChart: chart("line") };
});

const AGENT = "fixture";
const MIB = 1024 ** 2;

class FakeSource extends EventTarget {
  static all: FakeSource[] = [];
  readyState = 1;
  closed = false;
  constructor(readonly url: string) { super(); FakeSource.all.push(this); }
  close() { this.closed = true; this.readyState = 2; }
  open() { this.dispatchEvent(new Event("open")); }
  emit(frame: unknown) { this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(frame) })); }
  drop() { this.readyState = 0; this.dispatchEvent(new Event("error")); }
}
const live = () => FakeSource.all.filter(source => !source.closed);

type Wire = Record<string, unknown>;

/** A copy of `frame` with the dotted `path` set to `value`, or removed when `value` is undefined. */
function edited(frame: Wire, path: string, value: unknown): Wire {
  const copy = JSON.parse(JSON.stringify(frame)) as Wire;
  const keys = path.split(".");
  const last = keys.pop()!;
  const parent = keys.reduce<Wire>((node, key) => node[key] as Wire, copy);
  if (value === undefined) delete parent[last]; else parent[last] = value;
  return copy;
}

const thread = (id: number, name: string, state: string, cpuPercent: number | null, extra: Wire = {}) => ({
  id, name, state, daemon: true, priority: 5, cpuPercent, cpuTimeMs: cpuPercent === null ? null : 100, blockedCount: 0, blockedTimeMs: null, waitedCount: 0, waitedTimeMs: null,
  lockName: null, lockOwnerId: null, lockOwnerName: null, inNative: false, suspended: false, ...extra,
});

function wireFrame(at = 0, patch: { metrics?: Wire; threads?: Wire } = {}): Wire {
  const t = (seconds: number) => new Date(Date.parse("2026-11-17T10:00:00Z") + seconds * 1000).toISOString();
  return {
    agentId: AGENT, sampledAt: t(at),
    metrics: {
      capturedAt: t(at),
      runtime: { javaVersion: "21.0.4", javaHome: "/opt/jdk", osName: "Example OS", osVersion: "7", processors: 8, systemLoadAverage: 2.5, uptime: 3_600_000 },
      processCpuPercent: 25,
      memory: {
        heap: [{ name: "Eden Space", type: "HEAP", used: 128 * MIB, committed: 256 * MIB, max: 512 * MIB }],
        nonHeap: [{ name: "Metaspace", type: "NON_HEAP", used: 64 * MIB, committed: 80 * MIB, max: -1 }],
        buffer: [{ name: "direct", type: "BUFFER", used: 8 * MIB, committed: 8 * MIB, max: -1 }],
      },
      garbageCollectors: [{ name: "G1 Young", collectionCount: 42, collectionTime: 1500 }],
      connectors: [{ name: "http-nio-8080", objectName: "Catalina:type=ThreadPool,name=\"http-nio-8080\"", currentThreadsBusy: 3, maxThreads: 200 }],
      dataSources: [{ name: "orders-pool", objectName: "com.zaxxer.hikari:type=Pool (orders)", ActiveConnections: 2, IdleConnections: 8 }],
      series: { collectors: ["G1 Young"], connectors: ["http-nio-8080"], dataSources: ["orders-pool"] },
      ...patch.metrics,
    },
    threads: {
      sampledMs: 200, cpuTimeEnabled: true, deadlocked: [],
      threads: [
        thread(11, "pool-1-worker", "RUNNABLE", 12),
        thread(12, "http-nio-1", "RUNNABLE", 40.2),
        thread(13, "idle-worker", "WAITING", 0),
        thread(14, "Reference Handler", "WAITING", null),
        thread(15, "db-writer", "BLOCKED", 3.1, { lockName: "java.util.concurrent.locks.ReentrantLock", lockOwnerId: 11, lockOwnerName: "pool-1-worker" }),
        thread(16, "arthas-command", "RUNNABLE", 99),
        thread(17, "timer", "TIMED_WAITING", 0.4),
        thread(18, "telltale-operation", "RUNNABLE", 70.1),
        thread(19, "telltale-hub", "TIMED_WAITING", 55),
      ],
      ...patch.threads,
    },
  };
}

const json = (body: unknown) => new Response(JSON.stringify(body));
const envelope = (frame: unknown) => json({ success: true, output: JSON.stringify(frame) });

type Request = { url: string; init?: RequestInit };
function stubTop(reply: (call: number) => Response | Promise<Response> = () => envelope(wireFrame())) {
  const requests: Request[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => { requests.push({ url, ...(init ? { init } : {}) }); return reply(requests.length); }));
  return requests;
}

function renderDashboard({ agent = AGENT, client = new QueryClient({ defaultOptions: { queries: { retry: false } } }) } = {}) {
  const tree = (name: string) => <QueryClientProvider client={client}><JvmDashboard agent={name} /></QueryClientProvider>;
  const view = render(tree(agent));
  return { ...view, client, switchTo: (name: string) => view.rerender(tree(name)) };
}

const hidden = (value: boolean) => {
  Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (value ? "hidden" : "visible") });
  document.dispatchEvent(new Event("visibilitychange"));
};

beforeEach(() => {
  FakeSource.all = [];
  vi.stubGlobal("EventSource", FakeSource);
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  window.localStorage.clear();
});
afterEach(() => {
  Reflect.deleteProperty(document, "visibilityState");
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  window.history.replaceState(null, "", "/");
});

const cpuPanel = () => screen.getByText("CPU / load").closest("div.rounded-lg") as HTMLElement;

/** The process CPU value of each row the "CPU / load" chart was given, oldest first; null for a gap. */
function cpuTrend() {
  const rows = JSON.parse(cpuPanel().querySelector("[data-chart]")?.textContent ?? "[]") as Array<Record<string, unknown>>;
  return rows.map(row => Object.entries(row).find(([key]) => key.endsWith("/cpu"))?.[1]);
}
const metric = (label: string) => document.querySelector<HTMLElement>(`[data-metric="${label}"]`)!;
const hotRows = () => within(screen.getByRole("region", { name: "Hottest threads" })).getAllByRole("row").slice(1).map(row => within(row).getAllByRole("cell")[0]!.textContent);

describe("live snapshot", () => {
  it("shows tiles, thread-state counts, runtime, GC, memory pools, connectors, data sources and the hottest threads from one frame", async () => {
    stubTop();
    renderDashboard();
    expect(await screen.findByText("http-nio-1")).toBeInTheDocument();
    expect(metric("Process CPU")).toHaveTextContent("25.0%");
    expect(metric("Load average")).toHaveTextContent("2.50 / 8 cores");
    const strip = screen.getByTestId("stat-strip");
    expect(within(strip).getAllByText(/^(Threads|Runnable|Blocked|Waiting|Timed waiting)$/).map(node => node.textContent)).toEqual(["Threads", "Runnable", "Blocked", "Waiting", "Timed waiting"]);
    expect(strip).toHaveTextContent(/Threads\s*9/);
    expect(strip).toHaveTextContent(/Runnable\s*4/);
    expect(strip).toHaveTextContent(/Blocked\s*1/);
    expect(screen.getByText("Example OS 7")).toBeInTheDocument();
    expect(screen.getByText("G1 Young")).toBeInTheDocument();
    expect(document.querySelector('[data-pool="Eden Space"]')).toHaveTextContent("128 MB / 512 MB");
    expect(document.querySelector('[data-pool="Metaspace"]')).toHaveTextContent("no max");
    expect(screen.getByRole("region", { name: "Server connectors" })).toHaveTextContent("http-nio-8080");
    expect(screen.getByRole("region", { name: "Data sources" })).toHaveTextContent("orders-pool");
  });

  it("reads the frame once and then follows the stream, asking the JVM for nothing but its top sample", async () => {
    const requests = stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    expect(requests).toHaveLength(1);
    expect(requests[0]!.url).toBe("/api/v1/jvm/top");
    expect(JSON.parse(requests[0]!.init!.body as string)).toEqual({ agent: AGENT, once: true, format: "json" });
    expect(live().map(source => source.url)).toEqual([`/api/v1/jvm/top?${new URLSearchParams({ agent: AGENT, follow: "1" })}`]);
    expect(requests.some(request => request.url.includes("/api/agents/"))).toBe(false);
  });

  it("shows a collector whose count and time the JVM reports as -1 as Unavailable, not -1", async () => {
    const collectors = [{ name: "G1 Young", collectionCount: -1, collectionTime: -1 }, { name: "G1 Old", collectionCount: 3, collectionTime: -1 }];
    stubTop(() => envelope(wireFrame(0, { metrics: { garbageCollectors: collectors } })));
    renderDashboard();
    await screen.findByText("http-nio-1");
    expect(document.querySelector('[data-metric="G1 Young"]')).toHaveTextContent(/^G1 YoungUnavailable$/i);
    expect(document.querySelector('[data-metric="G1 Old"]')).toHaveTextContent(/3.*Unavailable/);
    expect(document.querySelector('[data-metric="G1 Old"]')).not.toHaveTextContent("-1");
  });

  it("shows an unavailable process CPU as Unavailable, not 0.0%, when the frame omits it", async () => {
    const frame = edited(wireFrame(), "metrics.processCpuPercent", undefined);
    stubTop(() => envelope(frame));
    renderDashboard();
    await screen.findByText("http-nio-1");
    expect(metric("Process CPU")).toHaveTextContent("Unavailable");
    expect(metric("Process CPU")).not.toHaveTextContent("0.0%");
  });

  it("says why there is no hottest-thread list when the JVM does not report thread CPU", async () => {
    const frame = wireFrame(0, { threads: { cpuTimeEnabled: false, threads: [thread(1, "main", "RUNNABLE", null, { cpuTimeMs: null })] } });
    stubTop(() => envelope(frame));
    renderDashboard();
    expect(await screen.findByText(/does not report per-thread CPU time/)).toBeInTheDocument();
    expect(within(screen.getByRole("region", { name: "Hottest threads" })).queryByRole("row", { name: /main/ })).toBeNull();
    expect(within(screen.getByTestId("stat-strip")).getByText(/CPU timing off/)).toBeInTheDocument();
  });

  it("builds a section only for the pool groups the JVM has", async () => {
    stubTop(() => envelope(wireFrame(0, { metrics: { connectors: [], dataSources: [] } })));
    renderDashboard();
    await screen.findByText("http-nio-1");
    expect(screen.queryByRole("region", { name: "Server connectors" })).toBeNull();
    expect(screen.queryByRole("region", { name: "Data sources" })).toBeNull();
  });
});

describe("hottest threads", () => {
  it("lists the ten busiest threads by CPU, leaving out threads with no CPU sample and the ones the telltale agent and other diagnostics tools started", async () => {
    stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    expect(hotRows()).toEqual(["http-nio-1", "pool-1-worker", "db-writer", "timer", "idle-worker"]);
    const cap = Array.from({ length: 14 }, (_, index) => thread(100 + index, `busy-${index}`, "RUNNABLE", index + 1));
    FakeSource.all[0]!.open();
    act(() => FakeSource.all[0]!.emit(wireFrame(2, { threads: { threads: cap } })));
    await waitFor(() => expect(hotRows()).toHaveLength(10));
    expect(hotRows()[0]).toBe("busy-13");
    expect(hotRows()[9]).toBe("busy-4");
  });

  it("opens the Threads tab at the thread of the row clicked", async () => {
    stubTop();
    renderDashboard();
    fireEvent.click(await screen.findByText("db-writer"));
    await waitFor(() => expect(window.location.pathname + window.location.search).toBe("/jvm/fixture/threads?thread=15"));
  });
});

describe("deadlock", () => {
  it("names each deadlocked thread and opens the Threads tab at the one clicked", async () => {
    stubTop(() => envelope(wireFrame(0, { threads: { deadlocked: [15, 11] } })));
    renderDashboard();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Deadlock");
    fireEvent.click(within(alert).getByRole("button", { name: "db-writer" }));
    await waitFor(() => expect(window.location.pathname + window.location.search).toBe("/jvm/fixture/threads?thread=15"));
  });

  it("shows no deadlock callout while none is detected", async () => {
    stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("frame validation", () => {
  it("refuses a malformed first snapshot with the field named, and offers Retry", async () => {
    const frame = edited(wireFrame(), "metrics.memory", undefined);
    const requests = stubTop(() => envelope(frame));
    renderDashboard();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Invalid JVM Top frame: metrics.memory must be an object");
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(requests).toHaveLength(2));
  });

  it("fails the stream on a malformed frame and keeps the last good frame marked stale", async () => {
    stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    const source = live()[0]!;
    source.open();
    act(() => source.emit(edited(wireFrame(2), "threads.threads", "none")));
    expect(await screen.findByRole("alert")).toHaveTextContent("Invalid JVM Top frame: threads.threads must be an array");
    expect(screen.getByText("Stale")).toBeInTheDocument();
    expect(screen.getByText("http-nio-1")).toBeInTheDocument();
  });

  it("surfaces a failed first read as an error with its message while the page stays usable", async () => {
    stubTop(() => new Response("target unavailable", { status: 503 }));
    renderDashboard();
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("target unavailable");
    expect(within(errorCardOf(alert)).getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(screen.queryByText("Stale")).toBeNull();
  });
});

describe("stale marker", () => {
  it("marks the last snapshot stale when the stream drops, keeps showing it, and clears the mark when the stream returns", async () => {
    stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    const source = live()[0]!;
    source.open();
    act(() => source.drop());
    expect(await screen.findByText("Stale")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Connection lost");
    expect(screen.getByText("http-nio-1")).toBeInTheDocument();
    act(() => { source.readyState = 1; source.open(); source.emit(wireFrame(2)); });
    await waitFor(() => expect(screen.queryByText("Stale")).toBeNull());
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("retries a dropped stream with a new connection", async () => {
    stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    const source = live()[0]!;
    source.open();
    source.readyState = 2;
    act(() => source.dispatchEvent(new Event("error")));
    fireEvent.click(await screen.findByRole("button", { name: "Retry" }));
    await waitFor(() => expect(live()).toHaveLength(1));
    expect(FakeSource.all).toHaveLength(2);
  });
});

describe("pause", () => {
  it("closes the stream on Pause, keeps the frame, and reconnects on Resume live", async () => {
    const requests = stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    expect(live()).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Pause" }));
    expect(await screen.findByRole("button", { name: "Resume live" })).toBeInTheDocument();
    expect(live()).toHaveLength(0);
    expect(screen.getByText("Paused")).toBeInTheDocument();
    expect(screen.getByText("http-nio-1")).toBeInTheDocument();
    expect(requests).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Resume live" }));
    await waitFor(() => expect(live()).toHaveLength(1));
    expect(screen.queryByText("Paused")).toBeNull();
  });

  it("pauses while the browser tab is hidden and resumes when it is shown again", async () => {
    stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    act(() => hidden(true));
    await waitFor(() => expect(live()).toHaveLength(0));
    expect(screen.getByText("http-nio-1")).toBeInTheDocument();
    act(() => hidden(false));
    await waitFor(() => expect(live()).toHaveLength(1));
  });

  it("does not reconnect on a visible tab when the user paused", async () => {
    stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    fireEvent.click(screen.getByRole("button", { name: "Pause" }));
    act(() => hidden(true));
    act(() => hidden(false));
    await Promise.resolve();
    expect(live()).toHaveLength(0);
  });
});

describe("trends", () => {
  it("draws a trend from the stream's frames without ever polling the JVM", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const requests = stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    expect((await screen.findAllByText("Collecting data…")).length).toBeGreaterThan(0);
    const source = live()[0]!;
    source.open();
    act(() => source.emit(wireFrame(2, { metrics: { processCpuPercent: 40 } })));
    await waitFor(() => expect(cpuTrend()).toEqual([25, 40]));
    act(() => source.emit(wireFrame(4, { metrics: { processCpuPercent: 55 } })));
    await waitFor(() => expect(cpuTrend()).toEqual([25, 40, 55]));
    expect(screen.queryAllByText("Collecting data…")).toHaveLength(0);
    await act(async () => { await vi.advanceTimersByTimeAsync(120_000); });
    expect(requests).toHaveLength(1);
  });

  it("records a sample with no process CPU as a gap the legend reads as no data, not as zero or the last value", async () => {
    stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    const source = live()[0]!;
    source.open();
    act(() => source.emit(edited(wireFrame(2), "metrics.processCpuPercent", undefined)));
    await waitFor(() => expect(cpuTrend()).toEqual([25, null]));
    expect(cpuPanel()).toHaveTextContent(/process\s*no data/);
    expect(metric("Process CPU")).toHaveTextContent("Unavailable");
    act(() => source.emit(wireFrame(4, { metrics: { processCpuPercent: 30 } })));
    await waitFor(() => expect(cpuTrend()).toEqual([25, null, 30]));
    expect(cpuPanel()).toHaveTextContent(/process\s*30/);
  });

  it("does not seed the trend with a frame left in the cache by an earlier visit, and marks it stale until a fresh frame arrives", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(["jvm-top", AGENT], parseFrame(edited(wireFrame(-600), "metrics.processCpuPercent", 99)), { updatedAt: Date.now() - 600_000 });
    stubTop(() => new Promise<Response>(() => {}));
    renderDashboard({ client });
    expect(await screen.findByText("http-nio-1")).toBeInTheDocument();
    expect(screen.getByText("Stale")).toBeInTheDocument();
    const source = live()[0]!;
    source.open();
    act(() => source.emit(wireFrame(2, { metrics: { processCpuPercent: 40 } })));
    await waitFor(() => expect(screen.queryByText("Stale")).toBeNull());
    act(() => source.emit(wireFrame(4, { metrics: { processCpuPercent: 55 } })));
    await waitFor(() => expect(cpuTrend()).toEqual([40, 55]));
  });

  it("does not mark a frame stale when it was cached within the stream cadence", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    client.setQueryData(["jvm-top", AGENT], parseFrame(wireFrame()), { updatedAt: Date.now() - 500 });
    stubTop(() => new Promise<Response>(() => {}));
    renderDashboard({ client });
    await screen.findByText("http-nio-1");
    expect(screen.queryByText("Stale")).toBeNull();
  });
});

describe("lifecycle", () => {
  it("closes the stream on unmount and neither reconnects nor requests anything afterwards", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const requests = stubTop();
    const view = renderDashboard();
    await screen.findByText("http-nio-1");
    expect(live()).toHaveLength(1);
    view.unmount();
    expect(live()).toHaveLength(0);
    const sources = FakeSource.all.length;
    await vi.advanceTimersByTimeAsync(120_000);
    expect(requests).toHaveLength(1);
    expect(FakeSource.all).toHaveLength(sources);
  });

  it("closes the stream of the old agent when the agent changes, and follows only the new one", async () => {
    const requests = stubTop(call => envelope(edited(wireFrame(), "agentId", call === 1 ? "first" : "second")));
    const view = renderDashboard({ agent: "first" });
    await screen.findByText(/first · sampled/);
    expect(live().map(source => source.url)).toEqual([`/api/v1/jvm/top?${new URLSearchParams({ agent: "first", follow: "1" })}`]);
    view.switchTo("second");
    await screen.findByText(/second · sampled/);
    expect(live().map(source => source.url)).toEqual([`/api/v1/jvm/top?${new URLSearchParams({ agent: "second", follow: "1" })}`]);
    expect(requests.map(request => JSON.parse(request.init!.body as string).agent)).toEqual(["first", "second"]);
  });

  it("sends no request and opens no stream while the document is hidden, and starts when it is shown", async () => {
    hidden(true);
    const requests = stubTop();
    renderDashboard();
    await new Promise(resolve => setTimeout(resolve, 100));
    expect(requests).toHaveLength(0);
    expect(FakeSource.all).toHaveLength(0);
    act(() => hidden(false));
    expect(await screen.findByText("http-nio-1")).toBeInTheDocument();
    expect(requests).toHaveLength(1);
    expect(live()).toHaveLength(1);
  });
});

describe("layout", () => {
  it("uses shared components for every region and no native table, select or progress bar", async () => {
    stubTop();
    const { container } = renderDashboard();
    await screen.findByText("http-nio-1");
    expect(screen.getByRole("button", { name: "Collapse Runtime" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Collapse Garbage collection" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Collapse Memory pools" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Collapse Hottest threads" })).toBeInTheDocument();
    expect(container.querySelector("progress, select, textarea")).toBeNull();
  });

  it("keeps the layout of each agent under its own storage key", async () => {
    stubTop();
    renderDashboard();
    await screen.findByText("http-nio-1");
    await waitFor(() => expect(window.localStorage.length).toBeGreaterThan(0));
    expect(Object.keys(window.localStorage).some(key => key.includes(`telltale.jvm.${AGENT}.dashboard`))).toBe(true);
  });
});
