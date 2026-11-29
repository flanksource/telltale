import type { JvmMemoryPool, JvmMetrics as Metrics, JvmPoolMetric, JvmThread, JvmThreadsSnapshot } from "@flanksource/clicky-ui/jvm";

/** One `/api/v1/jvm/top` frame: the agent's metrics and thread sample taken together. */
export interface Frame { agentId: string; sampledAt: string; metrics: Metrics; threads: JvmThreadsSnapshot }

/** `read` yields whatever the snapshot holds, so a value that is absent or not a number is left out of the series rather than plotted. */
export interface Metric { id: string; label: string; unit: string; read: (snapshot: Metrics) => unknown }
export interface MetricPanel { title: string; series: Metric[] }

export function appendSnapshot(history: Metrics[], snapshot: Metrics): Metrics[] {
  if (!Number.isFinite(Date.parse(snapshot.capturedAt))) throw new Error(`Invalid JVM metric timestamp: ${snapshot.capturedAt}`);
  const observations = [...history.filter(item => item.capturedAt !== snapshot.capturedAt), snapshot]
    .sort((a, b) => Date.parse(a.capturedAt) - Date.parse(b.capturedAt));
  const cutoff = Date.parse(observations[observations.length - 1]!.capturedAt) - 3600000;
  return observations.filter(item => Date.parse(item.capturedAt) >= cutoff).slice(-240);
}

/** One point per snapshot. A snapshot that lacks the value, or holds a negative (unsupported) or non-numeric one, is a null point: a gap, never zero. */
export function metricPoints(history: Metrics[], metric: Metric): Array<{ at: string; value: number | null }> {
  return history.map(snapshot => {
    const value = metric.read(snapshot);
    return { at: snapshot.capturedAt, value: typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : null };
  });
}

export function trendPanels(snapshot: Metrics): MetricPanel[] {
  return [
    { title: "Memory", series: (["heap", "nonHeap", "buffer"] as const).flatMap(group => snapshot.memory[group].map(pool => ({
      id: `memory/${group}/${pool.name}`, label: pool.name, unit: "bytes",
      read: (value: Metrics) => value.memory[group].find(item => item.name === pool.name)?.used,
    }))) },
    { title: "CPU / load", series: [
      { id: "cpu", label: "process", unit: "percent", read: (value: Metrics) => value.processCpuPercent },
      { id: "load", label: "load", unit: "short", read: (value: Metrics) => value.runtime.systemLoadAverage },
    ] },
    { title: "Garbage collection", series: snapshot.garbageCollectors.map(gc => ({
      id: `gc/${gc.name}`, label: gc.name, unit: "ms",
      read: (value: Metrics) => value.garbageCollectors.find(item => item.name === gc.name)?.collectionTime,
    })) },
    { title: "Server threads", series: snapshot.connectors.flatMap(connector => (["currentThreadsBusy", "maxThreads"] as const).map(field => ({
      id: `connector/${connector.name}/${field}`, label: `${connector.name} ${field === "currentThreadsBusy" ? "busy" : "max"}`, unit: "short",
      read: (value: Metrics) => value.connectors.find(item => item.name === connector.name)?.[field],
    }))) },
  ].filter(panel => panel.series.length > 0);
}

type Json = Record<string, unknown>;

function fail(path: string, expected: string, got: unknown): never {
  throw new Error(`Invalid JVM Top frame: ${path} must be ${expected}, got ${got === undefined ? "nothing" : JSON.stringify(got).slice(0, 80)}`);
}
const object = (value: unknown, path: string): Json => typeof value === "object" && value !== null && !Array.isArray(value) ? value as Json : fail(path, "an object", value);
const array = (value: unknown, path: string): unknown[] => Array.isArray(value) ? value : fail(path, "an array", value);
const text = (value: unknown, path: string): string => typeof value === "string" ? value : fail(path, "a string", value);
const identifier = (value: unknown, path: string): string => typeof value === "string" && value !== "" ? value : fail(path, "a non-empty string", value);
const number = (value: unknown, path: string): number => typeof value === "number" && Number.isFinite(value) ? value : fail(path, "a finite number", value);
const flag = (value: unknown, path: string): boolean => typeof value === "boolean" ? value : fail(path, "a boolean", value);
const numberOrNull = (value: unknown, path: string): number | null => value === null ? null : typeof value === "number" && Number.isFinite(value) ? value : fail(path, "a number or null", value);
const textOrNull = (value: unknown, path: string): string | null => value === null ? null : typeof value === "string" ? value : fail(path, "a string or null", value);
const timestamp = (value: unknown, path: string): string => Number.isFinite(Date.parse(text(value, path))) ? value as string : fail(path, "an ISO timestamp", value);
const each = <T>(value: unknown, path: string, read: (item: unknown, path: string) => T): T[] => array(value, path).map((item, index) => read(item, `${path}[${index}]`));

function pool(value: unknown, path: string): JvmMemoryPool {
  const row = object(value, path);
  return { name: text(row.name, `${path}.name`), used: number(row.used, `${path}.used`), committed: number(row.committed, `${path}.committed`), max: number(row.max, `${path}.max`) };
}

function poolMetric(value: unknown, path: string): JvmPoolMetric {
  const row = object(value, path);
  return { ...row, name: text(row.name, `${path}.name`) };
}

/** `GarbageCollectorMXBean` reports -1 for a count or time the collector does not define; that is unknown, and any other negative is malformed. */
const undefinedAsNull = (value: unknown, path: string): number | null => value === -1 ? null : typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : fail(path, "a non-negative number or -1", value);

/** The Go side omits `processCpuPercent` when the JVM cannot measure it; the shared components take that as an explicit null. */
const cpu = (value: unknown, path: string): number | null => value === undefined ? null : numberOrNull(value, path);

function metrics(value: unknown, path: string): Metrics {
  const root = object(value, path);
  const runtime = object(root.runtime, `${path}.runtime`);
  const memory = object(root.memory, `${path}.memory`);
  return {
    capturedAt: timestamp(root.capturedAt, `${path}.capturedAt`),
    runtime: {
      javaVersion: text(runtime.javaVersion, `${path}.runtime.javaVersion`), osName: text(runtime.osName, `${path}.runtime.osName`), osVersion: text(runtime.osVersion, `${path}.runtime.osVersion`),
      processors: number(runtime.processors, `${path}.runtime.processors`), systemLoadAverage: number(runtime.systemLoadAverage, `${path}.runtime.systemLoadAverage`), uptime: number(runtime.uptime, `${path}.runtime.uptime`),
      ...(typeof runtime.javaHome === "string" && runtime.javaHome !== "" ? { javaHome: runtime.javaHome } : {}),
    },
    processCpuPercent: cpu(root.processCpuPercent, `${path}.processCpuPercent`),
    memory: { heap: each(memory.heap, `${path}.memory.heap`, pool), nonHeap: each(memory.nonHeap, `${path}.memory.nonHeap`, pool), buffer: each(memory.buffer, `${path}.memory.buffer`, pool) },
    garbageCollectors: each(root.garbageCollectors, `${path}.garbageCollectors`, (gc, at) => {
      const row = object(gc, at);
      return { name: text(row.name, `${at}.name`), collectionCount: undefinedAsNull(row.collectionCount, `${at}.collectionCount`), collectionTime: undefinedAsNull(row.collectionTime, `${at}.collectionTime`) };
    }),
    connectors: each(root.connectors, `${path}.connectors`, poolMetric),
    dataSources: each(root.dataSources, `${path}.dataSources`, poolMetric),
  };
}

function thread(value: unknown, path: string): JvmThread {
  const row = object(value, path);
  return {
    id: number(row.id, `${path}.id`), name: text(row.name, `${path}.name`), state: text(row.state, `${path}.state`), daemon: flag(row.daemon, `${path}.daemon`),
    cpuPercent: numberOrNull(row.cpuPercent, `${path}.cpuPercent`), cpuTimeMs: numberOrNull(row.cpuTimeMs, `${path}.cpuTimeMs`),
    lockName: textOrNull(row.lockName, `${path}.lockName`), lockOwnerId: numberOrNull(row.lockOwnerId, `${path}.lockOwnerId`), lockOwnerName: textOrNull(row.lockOwnerName, `${path}.lockOwnerName`),
  };
}

/** Validates a frame off the wire, so a malformed one is an error naming the field instead of a blank or zero tile. */
export function parseFrame(value: unknown): Frame {
  const root = object(value, "frame");
  const threads = object(root.threads, "threads");
  return {
    agentId: identifier(root.agentId, "agentId"), sampledAt: timestamp(root.sampledAt, "sampledAt"), metrics: metrics(root.metrics, "metrics"),
    threads: { sampledMs: number(threads.sampledMs, "threads.sampledMs"), cpuTimeEnabled: flag(threads.cpuTimeEnabled, "threads.cpuTimeEnabled"), deadlocked: each(threads.deadlocked, "threads.deadlocked", number), threads: each(threads.threads, "threads.threads", thread) },
  };
}
