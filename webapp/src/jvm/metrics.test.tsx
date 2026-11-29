import { describe, expect, it } from "vitest";
import type { JvmMetrics } from "@flanksource/clicky-ui/jvm";
import { appendSnapshot, metricPoints, parseFrame, trendPanels } from "./metrics";

export const snapshot: JvmMetrics = {
  capturedAt: "2026-11-13T10:00:00Z",
  runtime: { javaVersion: "21", osName: "Example OS", osVersion: "1", processors: 4, uptime: 60000, systemLoadAverage: 1.5 },
  processCpuPercent: 25,
  memory: { heap: [{ name: "Eden", used: 100, committed: 200, max: -1 }], nonHeap: [], buffer: [] },
  garbageCollectors: [{ name: "Young", collectionCount: 2, collectionTime: 12 }],
  connectors: [{ name: "http", currentThreadsBusy: 3, maxThreads: 100 }], dataSources: [],
};

describe("trend history", () => {
  it("keeps bounded chronological live samples and replaces repeated timestamps", () => {
    let history: JvmMetrics[] = [];
    for (let second = 0; second < 245; second++) history = appendSnapshot(history, { ...snapshot, capturedAt: new Date(Date.parse(snapshot.capturedAt) + second * 1000).toISOString() });
    expect(history).toHaveLength(240);
    expect(history[0]?.capturedAt).toBe("2026-11-13T10:00:05.000Z");
    const updated = appendSnapshot(history, { ...history[0]!, processCpuPercent: 50 });
    expect(updated).toHaveLength(240);
    expect(updated[0]?.processCpuPercent).toBe(50);
    expect(history[0]?.processCpuPercent).toBe(25);
  });

  it("rejects an invalid capture timestamp before it can become chart history", () => {
    expect(() => appendSnapshot([], { ...snapshot, capturedAt: "invalid" })).toThrow("Invalid JVM metric timestamp");
  });

  it("expires samples older than an hour behind the newest, rather than presenting a gap as current history", () => {
    expect(appendSnapshot([snapshot], { ...snapshot, capturedAt: "2026-11-13T12:00:00Z" })).toEqual([{ ...snapshot, capturedAt: "2026-11-13T12:00:00Z" }]);
    const edge = { ...snapshot, capturedAt: "2026-11-13T11:00:00Z" };
    expect(appendSnapshot([snapshot], edge).map(item => item.capturedAt)).toEqual([snapshot.capturedAt, edge.capturedAt]);
  });
});

describe("trend points", () => {
  const panels = trendPanels(snapshot);
  const series = (title: string, index: number) => panels.find(panel => panel.title === title)!.series[index]!;

  it("plots native units, one panel per kind of metric", () => {
    expect(panels.map(panel => panel.title)).toEqual(["Memory", "CPU / load", "Garbage collection", "Server threads"]);
    expect(series("CPU / load", 0).unit).toBe("percent");
    expect(series("Memory", 0).unit).toBe("bytes");
    expect(metricPoints([snapshot], series("Memory", 0))).toEqual([{ at: snapshot.capturedAt, value: 100 }]);
  });

  it("marks an unavailable value as a null point at its time instead of plotting zero or dropping the sample", () => {
    const cpu = series("CPU / load", 0);
    const load = series("CPU / load", 1);
    const unavailable: JvmMetrics = { ...snapshot, capturedAt: "2026-11-13T10:00:15Z", processCpuPercent: null, runtime: { ...snapshot.runtime, systemLoadAverage: -1 } };
    expect(metricPoints([snapshot, unavailable], cpu)).toEqual([{ at: snapshot.capturedAt, value: 25 }, { at: unavailable.capturedAt, value: null }]);
    expect(metricPoints([snapshot, unavailable], load)).toEqual([{ at: snapshot.capturedAt, value: 1.5 }, { at: unavailable.capturedAt, value: null }]);
    expect(metricPoints([], cpu)).toEqual([]);
  });

  it("marks a pool attribute the server reported as something other than a number, or not at all, as a null point", () => {
    const busy = series("Server threads", 0);
    const odd: JvmMetrics = { ...snapshot, capturedAt: "2026-11-13T10:00:15Z", connectors: [{ name: "http", currentThreadsBusy: "n/a" }] };
    const missing: JvmMetrics = { ...snapshot, capturedAt: "2026-11-13T10:00:30Z", connectors: [] };
    expect(metricPoints([snapshot, odd, missing], busy).map(point => point.value)).toEqual([3, null, null]);
  });

  it("makes a collector whose time is unknown a gap in the GC trend, and a collection time of 0 a point", () => {
    const gc = series("Garbage collection", 0);
    const at = (seconds: number, collectionTime: number | null): JvmMetrics => ({ ...snapshot, capturedAt: `2026-11-13T10:00:${String(seconds).padStart(2, "0")}Z`, garbageCollectors: [{ name: "Young", collectionCount: 2, collectionTime }] });
    expect(metricPoints([at(0, 0), at(15, null), at(30, 12)], gc).map(point => point.value)).toEqual([0, null, 12]);
  });

  it("keeps a measured zero as zero", () => {
    expect(metricPoints([{ ...snapshot, processCpuPercent: 0 }], series("CPU / load", 0))).toEqual([{ at: snapshot.capturedAt, value: 0 }]);
  });
});

type Json = Record<string, unknown>;

const frame = (): Json => ({
  agentId: "fixture", sampledAt: "2026-11-17T10:00:00Z",
  metrics: { ...snapshot, series: { collectors: ["Young"], connectors: [], dataSources: [] } },
  threads: { sampledMs: 200, cpuTimeEnabled: true, deadlocked: [], threads: [{ id: 7, name: "worker", state: "RUNNABLE", daemon: false, priority: 5, cpuPercent: 12.5, cpuTimeMs: 40, blockedCount: 0, blockedTimeMs: null, lockName: null, lockOwnerId: null, lockOwnerName: null }] },
});

function edit(path: string, value: unknown): Json {
  const root = JSON.parse(JSON.stringify(frame())) as Json;
  const keys = path.split(".");
  const last = keys.pop()!;
  const parent = keys.reduce<Json>((node, key) => (Array.isArray(node[key]) ? (node[key] as Json[])[0]! : node[key]) as Json, root);
  if (value === undefined) delete parent[last]; else parent[last] = value;
  return root;
}

describe("parseFrame", () => {
  it("accepts a frame the Go side emits and keeps the fields the dashboard reads", () => {
    const parsed = parseFrame(frame());
    expect(parsed.agentId).toBe("fixture");
    expect(parsed.metrics.runtime.javaVersion).toBe("21");
    expect(parsed.metrics.memory.heap).toEqual([{ name: "Eden", used: 100, committed: 200, max: -1 }]);
    expect(parsed.threads.threads[0]).toMatchObject({ id: 7, name: "worker", state: "RUNNABLE", cpuPercent: 12.5, lockOwnerId: null });
  });

  it("reads an absent processCpuPercent as unavailable, which the Go side omits", () => {
    expect(parseFrame(edit("metrics.processCpuPercent", undefined)).metrics.processCpuPercent).toBeNull();
    expect(parseFrame(edit("metrics.processCpuPercent", null)).metrics.processCpuPercent).toBeNull();
    expect(parseFrame(edit("metrics.processCpuPercent", 0)).metrics.processCpuPercent).toBe(0);
  });

  it("reads a collector's -1 count or time as unknown (null), keeps 0 as 0, and leaves the other collector fields alone", () => {
    const collector = (count: number, time: number) => {
      const root = edit("metrics.garbageCollectors.collectionCount", count);
      ((root.metrics as Json).garbageCollectors as Json[])[0]!.collectionTime = time;
      return parseFrame(root).metrics.garbageCollectors;
    };
    expect(collector(-1, 12)).toEqual([{ name: "Young", collectionCount: null, collectionTime: 12 }]);
    expect(collector(-1, -1)).toEqual([{ name: "Young", collectionCount: null, collectionTime: null }]);
    expect(collector(0, 0)).toEqual([{ name: "Young", collectionCount: 0, collectionTime: 0 }]);
  });

  it("keeps a thread without a CPU sample as null, never 0", () => {
    expect(parseFrame(edit("threads.threads.cpuPercent", null)).threads.threads[0]?.cpuPercent).toBeNull();
  });

  it.each([
    ["a frame that is not an object", [], "frame must be an object"],
    ["no agent id", edit("agentId", ""), "agentId must be a non-empty string"],
    ["an unparseable sampledAt", edit("sampledAt", "yesterday"), "sampledAt must be an ISO timestamp"],
    ["no memory", edit("metrics.memory", undefined), "metrics.memory must be an object"],
    ["heap that is not a list", edit("metrics.memory.heap", {}), "metrics.memory.heap must be an array"],
    ["a pool whose used is not a number", edit("metrics.memory.heap.used", "1M"), "metrics.memory.heap[0].used must be a finite number"],
    ["a runtime without processors", edit("metrics.runtime.processors", undefined), "metrics.runtime.processors must be a finite number"],
    ["a collector count below -1", edit("metrics.garbageCollectors.collectionCount", -2), "metrics.garbageCollectors[0].collectionCount must be a non-negative number or -1"],
    ["a collector time that is a string", edit("metrics.garbageCollectors.collectionTime", "12"), "metrics.garbageCollectors[0].collectionTime must be a non-negative number or -1"],
    ["a CPU that is a string", edit("metrics.processCpuPercent", "25"), "metrics.processCpuPercent must be a number or null"],
    ["connectors that are not a list", edit("metrics.connectors", null), "metrics.connectors must be an array"],
    ["no deadlock list", edit("threads.deadlocked", null), "threads.deadlocked must be an array"],
    ["a thread without an id", edit("threads.threads.id", undefined), "threads.threads[0].id must be a finite number"],
    ["a thread with no CPU field at all", edit("threads.threads.cpuPercent", undefined), "threads.threads[0].cpuPercent must be a number or null"],
    ["CPU timing flag missing", edit("threads.cpuTimeEnabled", undefined), "threads.cpuTimeEnabled must be a boolean"],
  ])("refuses %s", (_name, value, message) => {
    expect(() => parseFrame(value)).toThrow(`Invalid JVM Top frame: ${message}`);
  });
});
