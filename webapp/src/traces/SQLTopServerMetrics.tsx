import { Sparkline, StatStrip, type SampleFrame, type StatStripItem } from "@flanksource/clicky-ui/data";

type Metric = "cpuPercent" | "readIOPS" | "writeIOPS" | "pageLifeExpectancySeconds" | "bufferUsagePercent";
type ServerMetrics = Partial<Record<Metric, number>> & { unavailable?: Partial<Record<Metric, string>> };
export type SQLTopSample = SampleFrame & { summary?: { engine?: string; serverMetrics?: ServerMetrics } };

const metrics: Record<Metric, { label: string; unit: string }> = {
  cpuPercent: { label: "Host CPU", unit: "%" },
  readIOPS: { label: "Read IOPS", unit: " ops/s" },
  writeIOPS: { label: "Write IOPS", unit: " ops/s" },
  pageLifeExpectancySeconds: { label: "Page life expectancy", unit: " s" },
  bufferUsagePercent: { label: "Shared buffers used", unit: "%" },
};

function trend(frames: SQLTopSample[], metric: Metric): number[] {
  const values: number[] = [];
  for (let i = frames.length - 1; i >= 0 && values.length < 30; i--) {
    const value = frames[i]?.summary?.serverMetrics?.[metric];
    if (value === undefined) break;
    values.push(value);
  }
  return values.reverse();
}

function metricItem({ key, label, reading, history }: { key: Metric; label: string; reading: ServerMetrics; history: SQLTopSample[] }): StatStripItem {
  const value = reading[key];
  if (value === undefined) return { label, value: "—", sub: reading.unavailable?.[key] ?? "Unavailable" };
  const values = trend(history, key);
  return {
    label,
    value: `${value.toLocaleString(undefined, { maximumFractionDigits: 1 })}${metrics[key].unit}`,
    ...(values.length > 1 ? { sub: <div role="group" aria-label={`${label} over time`}><Sparkline values={values} width={128} height={18} className="max-w-full" /></div> } : {}),
  };
}

export function SQLTopServerMetrics({ frame, frames }: { frame: SQLTopSample; frames: SQLTopSample[] }) {
  const summary = frame.summary;
  const reading = summary?.serverMetrics;
  if (!reading) return null;
  const sqlServer = summary.engine === "sqlserver";
  const keys: Metric[] = ["cpuPercent", "readIOPS", "writeIOPS", sqlServer ? "pageLifeExpectancySeconds" : "bufferUsagePercent"];
  const source = frames.filter(sample => sample.source === frame.source);
  const index = source.findIndex(sample => sample.id === frame.id);
  const history = index < 0 ? [frame] : source.slice(Math.max(0, index - 29), index + 1);
  const items = keys.map(key => metricItem({ key, label: sqlServer && key === "cpuPercent" ? "SQL Server CPU" : metrics[key].label, reading, history }));
  return <section aria-label="Database server metrics" className="shrink-0"><StatStrip items={items} /></section>;
}
