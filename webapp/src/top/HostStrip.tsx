import { MetricTile, StatStrip, type GaugeTone } from "@flanksource/clicky-ui/data";
import type { HostUsage, Overhead } from "./api";
import { formatBytes, formatRate } from "./groups";

const WARN_PERCENT = 60;
const DANGER_PERCENT = 85;

export function toneOf(percent: number): GaugeTone {
  if (percent >= DANGER_PERCENT) return "danger";
  if (percent >= WARN_PERCENT) return "warning";
  return "success";
}

const tenth = (value: number) => Math.round(value * 10) / 10;

const percentOf = (used: number, total: number) => (total > 0 ? Math.min(100, (100 * used) / total) : 0);

/** A CPU share as text; the first tick has none yet, which reads as a dash and not as 0%. */
const shareText = (percent: number | undefined) => (percent === undefined ? "–" : `${tenth(percent)}%`);

const iopsText = (ops: number | undefined) => (ops === undefined ? "–" : String(Math.round(ops)));

/** A CPU share as a bar filled to its share of all cores; none until the host has a second tick to measure one. */
function ShareTile({ label, percent }: { label: string; percent: number | undefined }) {
  return percent === undefined
    ? <MetricTile label={label} value="–" />
    : <MetricTile label={label} value={shareText(percent)} barPct={Math.min(100, percent)} tone={toneOf(percent)} />;
}

function MemoryTile({ label, used, total, empty }: { label: string; used: number; total: number; empty?: string }) {
  if (total <= 0) return <MetricTile label={label} value={empty ?? "–"} />;
  return <MetricTile label={label} value={`${formatBytes(used)} of ${formatBytes(total)}`} barPct={percentOf(used, total)} tone={toneOf(percentOf(used, total))} />;
}

/** The host's use at the latest live tick: CPU split between processes (user) and the kernel, memory and swap as bars, with the cores, load and disk, and what the tick cost telltale. */
export function HostStrip({ host, overhead }: { host: HostUsage; overhead?: Overhead }) {
  return (
    <section aria-label="Host" className="space-y-2">
      <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
        <ShareTile label="CPU user" percent={host.cpuUserPercent} />
        <ShareTile label="CPU kernel" percent={host.cpuSystemPercent} />
        <MemoryTile label="Memory" used={host.memoryUsedBytes} total={host.memoryTotalBytes} />
        <MemoryTile label="Swap" used={host.swapUsedBytes} total={host.swapTotalBytes} empty="no swap" />
      </div>
      <StatStrip
        columns={overhead ? 8 : 7}
        items={[
          { label: "Cores", value: host.cores, sub: "CPU % is of all cores" },
          { label: "CPU idle", value: shareText(host.cpuIdlePercent) },
          { label: "Disk read IOPS", value: iopsText(host.diskReadOps) },
          { label: "Disk write IOPS", value: iopsText(host.diskWriteOps) },
          { label: "Disk read/s", value: formatRate(host.diskReadBps) },
          { label: "Disk write/s", value: formatRate(host.diskWriteBps) },
          { label: "Load", value: [host.load1, host.load5, host.load15].map(load => load.toFixed(2)).join(" "), sub: "1 / 5 / 15 min" },
          ...(overhead ? [{ label: "telltale overhead", value: shareText(overhead.cpuPercent), sub: `CPU over 60s · ${Math.round(overhead.tickMillis)} ms/tick` }] : []),
        ]}
      />
    </section>
  );
}
