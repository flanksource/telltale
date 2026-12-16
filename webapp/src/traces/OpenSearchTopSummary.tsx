import { Badge, MetricTile, ProgressBar, StatStrip, type GaugeTone, type StatStripItem } from "@flanksource/clicky-ui/data";
import { formatDuration } from "@flanksource/clicky-ui/utils";
import { formatBytes } from "../top/groups";
import { toneOf } from "../top/HostStrip";

const metrics = [
  { key: "activeShardsPercent", label: "Active shards" },
  { key: "heapPercent", label: "Peak node heap" },
  { key: "cpuPercent", label: "Peak node CPU" },
] as const;

function stateTone(state: string): GaugeTone {
  switch (state) {
    case "green": case "completed": return "success";
    case "yellow": case "cancelled": case "task not observed": return "warning";
    case "red": case "failed": case "monitoring failed": return "danger";
    case "running": case "starting": case "between pages": return "info";
    default: return "neutral";
  }
}

const percentText = (value: number) => `${value.toLocaleString(undefined, { maximumFractionDigits: 1 })}%`;
const countText = (value: number) => value.toLocaleString();

export function OpenSearchTopSummary({ summary, observed }: { summary: Record<string, unknown> | undefined; observed: number }) {
  const state = typeof summary?.state === "string" ? summary.state : "";
  const cluster = summary?.clusterMetrics;
  const readings = cluster && typeof cluster === "object" ? cluster as Record<string, unknown> : {};
  const status = typeof readings.status === "string" ? readings.status : "";
  const tiles = metrics.flatMap(({ key, label }) => {
    const value = readings[key];
    if (typeof value !== "number" || !Number.isFinite(value)) return [];
    return <MetricTile key={key} label={label} value={percentText(value)} barPct={Math.max(0, Math.min(100, value))}
      tone={key === "activeShardsPercent" ? stateTone(status) : toneOf(value)} />;
  });
  const items: StatStripItem[] = [state ? { label: "Query state", value: state, tone: stateTone(state) } : { label: "Active searches", value: countText(observed) }];
  if (status) items.unshift({ label: "Cluster health", value: status, tone: stateTone(status), sub: typeof readings.cluster === "string" ? readings.cluster : null });
  if (typeof readings.searchQueue === "number") items.push({ label: "Peak search queue", value: countText(readings.searchQueue), tone: readings.searchQueue > 0 ? "warning" : "neutral" });
  return <section aria-label="OpenSearch activity" className="shrink-0 space-y-2">
    {tiles.length > 0 && <div className="grid grid-cols-2 gap-2 md:grid-cols-3">{tiles}</div>}
    <StatStrip items={items} />
  </section>;
}

function textCell(value: unknown) {
  return typeof value === "string" && value ? <span className="block truncate text-muted-foreground" title={value}>{value}</span> : "–";
}

function numberCell(format: (value: number) => string) {
  return (value: unknown) => <span className="block whitespace-nowrap text-right tabular-nums">{typeof value === "number" ? format(value) : "–"}</span>;
}

export const openSearchTopCellRenderers = {
  state: (value: unknown) => typeof value === "string" && value ? <Badge size="xs" tone={stateTone(value)} variant="soft">{value}</Badge> : "–",
  description: textCell,
  queryId: textCell,
  node: textCell,
  elapsedMs: numberCell(formatDuration),
  cpuMs: numberCell(formatDuration),
  memoryBytes: numberCell(formatBytes),
  rowsRead: numberCell(countText),
  percentComplete: (value: unknown) => {
    if (typeof value !== "number" || !Number.isFinite(value) || value < 0 || value > 100) return "–";
    return <div className="flex items-center justify-end gap-2 tabular-nums">
      <ProgressBar label="Query progress" total={100} height="h-1.5" className="w-12 shrink-0"
        segments={[{ count: value, color: "bg-primary", label: "complete" }]} formatValue={percentText} />
      <span>{percentText(value)}</span>
    </div>;
  },
};
