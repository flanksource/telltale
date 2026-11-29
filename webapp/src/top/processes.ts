import type { ProcessSample, ProcessTarget, TopProcesses, Usage } from "./api";
import { originText, type SortDir } from "./groups";
import { isPinned } from "./hogs";

// The pure side of the process page: which target a path names, what the
// processes use in total, and which of them a view shows.

/** A numeric target is a process id (the process and its subtree); anything else is a program's name. */
export function parseTarget(target: string): ProcessTarget {
  return /^\d+$/.test(target) ? { pid: Number(target) } : { name: target };
}

/** The sum of the values that are known; unknown when none is, so a missing reading stays a dash and is not counted as zero. */
function sumKnown(values: Array<number | undefined>): number | undefined {
  const known = values.filter((value): value is number => value !== undefined);
  return known.length === 0 ? undefined : known.reduce((total, value) => total + value, 0);
}

/** What the processes use together. */
export function sumProcesses(processes: ProcessSample[]): Usage {
  const usage: Usage = { processes: processes.length, rssBytes: processes.reduce((total, process) => total + process.rssBytes, 0) };
  const optional = {
    swapBytes: sumKnown(processes.map(process => process.swapBytes)),
    compressedBytes: sumKnown(processes.map(process => process.compressedBytes)),
    cpuPercent: sumKnown(processes.map(process => process.cpuPercent)),
    diskReadBps: sumKnown(processes.map(process => process.diskReadBps)),
    diskWriteBps: sumKnown(processes.map(process => process.diskWriteBps)),
    netRxBps: sumKnown(processes.map(process => process.netRxBps)),
    netTxBps: sumKnown(processes.map(process => process.netTxBps)),
    sockets: sumKnown(processes.map(process => process.sockets)),
    connections: sumKnown(processes.map(process => process.connections)),
  };
  for (const [field, value] of Object.entries(optional)) if (value !== undefined) Object.assign(usage, { [field]: value });
  return usage;
}

export const METRICS = ["cpu", "rss", "compressed", "swap", "diskRead", "diskWrite", "netRx", "netTx", "sockets"] as const;

export type Metric = (typeof METRICS)[number];

export function metricValue(usage: Usage, metric: Metric): number | undefined {
  switch (metric) {
    case "cpu": return usage.cpuPercent;
    case "rss": return usage.rssBytes;
    case "compressed": return usage.compressedBytes;
    case "swap": return usage.swapBytes;
    case "diskRead": return usage.diskReadBps;
    case "diskWrite": return usage.diskWriteBps;
    case "netRx": return usage.netRxBps;
    case "netTx": return usage.netTxBps;
    case "sockets": return usage.sockets;
  }
}

/** One metric's total at each reading, skipping the readings where it was unknown. */
export function metricSeries(readings: TopProcesses[], metric: Metric): number[] {
  return readings.flatMap(reading => {
    const value = metricValue(sumProcesses(reading.processes), metric);
    return value === undefined ? [] : [value];
  });
}

export const PROCESS_SORT_KEYS = ["pid", "name", ...METRICS] as const;

export type ProcessSortKey = (typeof PROCESS_SORT_KEYS)[number];

function compareBy(by: ProcessSortKey, a: ProcessSample, b: ProcessSample): number {
  if (by === "pid") return a.pid - b.pid;
  if (by === "name") return a.name.localeCompare(b.name);
  return (metricValue(a, by) ?? 0) - (metricValue(b, by) ?? 0);
}

/** The processes by a column, highest (or last) first by default; pinned hogs stay ahead of the rest, and ties go by pid. */
export function sortProcesses(processes: ProcessSample[], { by, dir = "desc", sampledAt }: { by: ProcessSortKey; dir?: SortDir; sampledAt: string }): ProcessSample[] {
  const sign = dir === "desc" ? -1 : 1;
  return [...processes].sort((a, b) =>
    Number(isPinned(b, sampledAt)) - Number(isPinned(a, sampledAt)) || sign * compareBy(by, a, b) || a.pid - b.pid);
}

/** The processes whose name, command, owner or origin hold the text, case-insensitively. */
export function filterProcesses(processes: ProcessSample[], q: string): ProcessSample[] {
  const needle = q.trim().toLowerCase();
  if (!needle) return processes;
  return processes.filter(process => [process.name, process.command, process.origin.owner, originText(process.origin)].some(field => field?.toLowerCase().includes(needle)));
}
