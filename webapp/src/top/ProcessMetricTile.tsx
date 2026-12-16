import { LabeledSparkline, RadialGauge } from "@flanksource/clicky-ui/data";
import type { HostUsage, Usage } from "./api";
import { formatBytes, formatCount, formatPercent, formatRate } from "./groups";
import { toneOf } from "./HostStrip";
import { metricValue, type Metric } from "./processes";

interface MetricView {
  metric: Metric;
  label: string;
  format: (value: number | undefined) => string;
  /** The value that fills the metric's gauge, from the host where it has a scale, else the peak of the readings kept. */
  max: (host: HostUsage | undefined, peak: number) => number;
}

const PEAK = (_host: HostUsage | undefined, peak: number) => Math.max(peak, 1);

export const METRIC_VIEWS: MetricView[] = [
  { metric: "cpu", label: "CPU %", format: formatPercent, max: (host, peak) => (host ? host.cores * 100 : Math.max(peak, 100)) },
  { metric: "rss", label: "RSS", format: formatBytes, max: (host, peak) => (host ? host.memoryTotalBytes : Math.max(peak, 1)) },
  { metric: "compressed", label: "Compressed", format: formatBytes, max: (host, peak) => (host ? host.memoryTotalBytes : Math.max(peak, 1)) },
  { metric: "swap", label: "Swap", format: formatBytes, max: (host, peak) => host?.swapTotalBytes || Math.max(peak, 1) },
  { metric: "diskRead", label: "Disk read/s", format: formatRate, max: PEAK },
  { metric: "diskWrite", label: "Disk write/s", format: formatRate, max: PEAK },
  { metric: "netRx", label: "Net in/s", format: formatRate, max: PEAK },
  { metric: "netTx", label: "Net out/s", format: formatRate, max: PEAK },
  { metric: "sockets", label: "Sockets", format: formatCount, max: PEAK },
];

/** One total of the page's processes as a gauge against the host's scale, and its trend over the readings kept. Kept apart from the shared MetricTile, which draws a bar and no trend. */
export function ProcessMetricTile({ view, usage, host, series }: { view: MetricView; usage: Usage; host: HostUsage | undefined; series: number[] }) {
  const value = metricValue(usage, view.metric);
  const max = view.max(host, Math.max(0, ...series));
  const text = view.format(value);
  return (
    <div className="w-[15.5rem] max-w-full space-y-2 rounded-lg border border-border bg-card p-3" data-metric={view.metric}>
      <RadialGauge
        value={value ?? 0}
        max={max}
        size={44}
        thickness={5}
        tone={value === undefined ? "neutral" : view.metric === "cpu" || view.metric === "rss" ? toneOf((100 * value) / max) : "info"}
        title={`${view.label}: ${text}`}
        label={<span className="flex flex-col"><span className="text-xs text-muted-foreground">{view.label}</span><span className="text-lg font-semibold tabular-nums">{text}</span></span>}
      />
      <LabeledSparkline label={`${view.label} trend`} values={series} format={number => view.format(number)} />
    </div>
  );
}
