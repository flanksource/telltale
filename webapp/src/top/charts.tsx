import { DetailEmptyState } from "@flanksource/clicky-ui/components";
import { TrendChart, type TrendSeries } from "@flanksource/clicky-ui/data";
import { topCpuSeries } from "./groups";
import type { Frame } from "./api";

const CHART = { width: 960, height: 220 };

/** The total CPU % of the groups that peaked highest over the ticks, one line each; a tick where a group is absent, or its rate is not yet computable, is a gap in its line rather than a zero. */
export function CpuChart({ frames, count = 5 }: { frames: Frame[]; count?: number }) {
  const series = topCpuSeries(frames, count);
  if (frames.length < 2 || series.length === 0) return <DetailEmptyState label="A chart needs at least two ticks." />;
  return (
    <TrendChart
      {...CHART}
      x={frames.map(frame => `tick ${frame.tick}`)}
      series={series.map((line): TrendSeries => ({ label: line.name, values: line.values }))}
      yFormat={value => `${value}%`}
    />
  );
}
